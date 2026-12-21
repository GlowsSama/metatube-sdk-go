package model

import "time"

const (
	GenreDecisionTableName = "genre_decisions"
	GenreUnmappedTableName = "genre_unmapped"
)

// GenreDecision 用户对未收录流派原文的决定：收录成某个规范标签，或判为非内容（Tag 为空）。
type GenreDecision struct {
	SourceGenre string    `json:"source_genre" gorm:"primaryKey"`
	RawGenre    string    `json:"raw_genre"`
	Tag         string    `json:"tag"`
	DecidedAt   time.Time `json:"decided_at"`
}

func (GenreDecision) TableName() string { return GenreDecisionTableName }

// GenreUnmapped 记录来源给过、但映射表与用户决定都没收录的流派原文。
type GenreUnmapped struct {
	SourceGenre string    `json:"source_genre" gorm:"primaryKey"`
	RawGenre    string    `json:"raw_genre"`
	Count       int       `json:"count"`
	LastSeen    time.Time `json:"last_seen"`
}

func (GenreUnmapped) TableName() string { return GenreUnmappedTableName }
