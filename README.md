# MetaTube SDK Go

[![Build Status](https://img.shields.io/github/actions/workflow/status/metatube-community/metatube-sdk-go/docker.yml?branch=main&style=flat-square&logo=github-actions)](https://github.com/metatube-community/metatube-sdk-go/actions/workflows/release.yml)
[![Go Linter](https://img.shields.io/github/actions/workflow/status/metatube-community/metatube-sdk-go/linter.yml?style=flat-square&branch=main&logo=githubactions&label=golangci-lint)](https://github.com/metatube-community/metatube-sdk-go/actions/workflows/linter.yml)
[![Require Go Version](https://img.shields.io/badge/go-%3E%3D1.25-30dff3?style=flat-square&logo=go)](https://github.com/metatube-community/metatube-sdk-go/blob/main/go.mod)
[![GitHub License](https://img.shields.io/github/license/metatube-community/metatube-sdk-go?color=e4682a&logo=apache&style=flat-square)](https://github.com/metatube-community/metatube-sdk-go/blob/main/LICENSE)
[![Tag](https://img.shields.io/github/v/tag/metatube-community/metatube-sdk-go?color=%23ff8936&logo=fitbit&style=flat-square)](https://github.com/metatube-community/metatube-sdk-go/tags)

Metadata Tube SDK in Golang.

## Contents

- [MetaTube SDK Go](#metatube-sdk-go)
    - [Contents](#contents)
    - [Features](#features)
    - [Installation](#installation)
    - [Credits](#credits)
    - [License](#license)

## Features

- Supported platforms
    - Linux
    - Darwin
    - Windows
    - BSD(s)
- Supported Databases
    - [SQLite](https://gitlab.com/cznic/sqlite)
    - [PostgreSQL](https://github.com/jackc/pgx)
- Image processing
    - Auto cropping
    - Badge support
    - Face detection
    - Image hashing
- RESTful API
- 20+ providers
- Text translation

## Providers

Metadata providers are registered at startup and exposed through
`/v1/providers`. Movie providers include Japanese and international sources
such as `FANZA`, `HEYZO`, `DUGA`, `SOD`, `JavLibrary`, `JavBus`, `MissAV`,
`AVMOO`, `AVSOX`, `FC2`, `FC2CMADB`, `FC2DB`, `FC2HUB`, `Fantia`, `MGS`,
`Caribbeancom`, `1Pondo`, `10Musume`, `Pacopacomama`, `Muramura`, and others.

Standard numbers such as `SONE-065` are resolved through the selected provider.
HEYZO uses numeric IDs such as `0841` (or `HEYZO-0841`) and DUGA uses lowercase
work IDs such as `glory-4262`. SOD keeps standard numbers such as `START-695`
and can enrich recent SOD releases with metadata from FANZA.

## FlareSolverr

Providers backed by the shared Colly scraper can use a
[FlareSolverr](https://github.com/FlareSolverr/FlareSolverr) endpoint to solve
Cloudflare challenges and other anti-bot responses. Most providers attempt
direct HTTP requests first and call FlareSolverr only for challenge responses.
HEYZO prefers FlareSolverr when configured because bare HTTP requests to its
detail pages are rejected; DUGA falls back to FlareSolverr when its checkjs
cookie flow still returns a loading/503 page.

The recommended setup is to enter the FlareSolverr endpoint in the MetaTube
Jellyfin/Emby plugin configuration. The plugin synchronizes it with the server
before metadata and image requests, including after a server restart. Leave the
field empty to disable FlareSolverr.

The endpoint may include or omit `/v1`. When both services run in Docker, use
the FlareSolverr container's service name (for example
`http://flaresolverr:8191/v1`) rather than `localhost`, which points back to the
MetaTube container.

Server environment variables can still provide an initial configuration for
individual providers, for example:

```sh
MT_MOVIE_PROVIDER_HEYZO__FLARESOLVERR=http://192.168.1.10:8191/v1
```

The same `flaresolverr` key can be set per provider (or globally with
`MT_PROVIDER_<PROVIDER>__FLARESOLVERR`). A setting synchronized by the plugin
takes effect at runtime and overrides the startup value.

## Installation

To install this package, you first need [Go](https://golang.org/) installed (**go1.25+ is required**), then you can use
the below Go command to install SDK.

```sh
go get -u github.com/metatube-community/metatube-sdk-go
```

## Fantia providers

`Fantia` handles `https://fantia.jp/products/<id>` and keeps the existing
`FANTIA-<id>` numbering. `FantiaPost` handles
`https://fantia.jp/posts/<id>` with `FANTIA-POST-<id>` numbering. Product
descriptions prefer the full page text; post descriptions include visible blog
content alongside the post introduction.

Public pages work without a login. For content that requires a session, set the
`_session_id` cookie value in `FANTIA_SESSION_ID` to share it between both
providers. You can override it for each provider using
`MT_MOVIE_PROVIDER_FANTIA__SESSION_ID` or
`MT_MOVIE_PROVIDER_FANTIAPOST__SESSION_ID` (or the `session_id` movie-provider
config key when embedding the SDK). Keep the value in your deployment's secret
store; do not put it in source code or commit it to the repository. Requests
use canonical HTTPS Fantia URLs, and the session cookie is scoped to
`fantia.jp` and marked Secure.

## Credits

| Library														                                           | Description																						                                                                    |
|-----------------------------------------------------------------|------------------------------------------------------------------------------------------------------|
| [gocolly/colly](https://github.com/gocolly/colly)			            | Elegant Scraper and Crawler Framework for Golang													                                        |
| [gin-gonic/gin](https://github.com/gin-gonic/gin)			            | Gin is a HTTP web framework written in Go															                                             |
| [gorm.io/gorm](https://gorm.io/)								                        | The fantastic ORM library for Golang																                                                 |
| [esimov/pigo](https://github.com/esimov/pigo)				               | Fast face detection, pupil/eyes localization and facial landmark points detection library in pure Go |
| [robertkrimen/otto](https://github.com/robertkrimen/otto)       | A JavaScript interpreter in Go (golang)                                                              |
| [modernc.org/sqlite](https://gitlab.com/cznic/sqlite)		         | Package sqlite is a CGo-free port of SQLite/SQLite3												                                      |
| [corona10/goimagehash](https://github.com/corona10/goimagehash) | Go Perceptual image hashing package																                                                  |
| [antchfx/xpath](https://github.com/antchfx/xpath)			            | XPath package for Golang, supports HTML, XML, JSON document query									                           |
| [gen2brain/jpegli](https://github.com/gen2brain/jpegli)         | Go encoder/decoder for JPEG based on jpegli                                                          |

## License

[Apache-2.0 License](https://github.com/metatube-community/metatube-sdk-go/blob/main/LICENSE)
