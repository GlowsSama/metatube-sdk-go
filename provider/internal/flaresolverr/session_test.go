package flaresolverr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSessionLifecycleAndRequests(t *testing.T) {
	var cmds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		cmd, _ := payload["cmd"].(string)
		cmds = append(cmds, cmd)
		w.Header().Set("Content-Type", "application/json")
		switch cmd {
		case "sessions.create":
			_, _ = w.Write([]byte(`{"status":"ok","session":"abc-123"}`))
		case "sessions.destroy":
			require.Equal(t, "abc-123", payload["session"])
			_, _ = w.Write([]byte(`{"status":"ok","message":"Session closed"}`))
		case "request.get", "request.post":
			require.Equal(t, "abc-123", payload["session"])
			resp := map[string]any{
				"status": "ok",
				"solution": map[string]any{
					"url": "https://example.test/work/1", "status": 200,
					"response": "<html>ok</html>", "userAgent": "UA",
					"cookies": []map[string]any{{"name": "sid", "value": "v1", "domain": "example.test"}},
				},
			}
			require.NoError(t, json.NewEncoder(w).Encode(resp))
		default:
			t.Fatalf("unexpected cmd %s", cmd)
		}
	}))
	defer srv.Close()

	client, err := NewClient(srv.URL, 0)
	require.NoError(t, err)
	sess, err := client.NewSession(context.Background())
	require.NoError(t, err)
	require.Equal(t, "abc-123", sess.ID())

	sol, err := sess.Get(context.Background(), "https://example.test/work/1", http.Header{"Referer": []string{"https://example.test/"}}, 5)
	require.NoError(t, err)
	require.Equal(t, 200, sol.Status)
	require.Equal(t, "<html>ok</html>", sol.Body)
	require.Len(t, sol.Cookies, 1)
	require.Equal(t, "sid", sol.Cookies[0].Name)

	sol, err = sess.Post(context.Background(), "https://example.test/verify", nil, []byte("a=1"), 1)
	require.NoError(t, err)
	require.NotNil(t, sol)

	require.NoError(t, sess.Close(context.Background()))
	require.NoError(t, sess.Close(context.Background()))
	require.Equal(t, []string{"sessions.create", "request.get", "request.post", "sessions.destroy"}, cmds)
}
