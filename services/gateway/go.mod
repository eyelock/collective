module github.com/eyelock/collective/services/gateway

go 1.26.0

require (
	github.com/google/uuid v1.6.0
	github.com/jackc/pgx/v5 v5.14.1
)

require (
	github.com/lestrrat-go/jwx/v3 v3.6.0
	github.com/riverqueue/river v0.51.3
	github.com/riverqueue/river/riverdriver/riverpgxv5 v0.51.3
	github.com/riverqueue/river/rivertype v0.51.3
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/emersion/go-imap/v2 v2.0.0-beta.10 // indirect
	github.com/emersion/go-message v0.18.2 // indirect
	github.com/emersion/go-sasl v0.0.0-20241020182733-b788ff22d5a6 // indirect
	github.com/kr/text v0.2.0 // indirect
	github.com/lestrrat-go/dsig v1.4.0 // indirect
	github.com/lestrrat-go/dsig-secp256k1 v1.0.0 // indirect
	github.com/lestrrat-go/httprc/v3 v3.0.6 // indirect
	github.com/lestrrat-go/option/v2 v2.0.0 // indirect
	github.com/riverqueue/river/riverdriver v0.51.3 // indirect
	github.com/riverqueue/river/rivershared v0.51.3 // indirect
	github.com/teambition/rrule-go v1.8.2 // indirect
	github.com/tidwall/gjson v1.20.0 // indirect
	github.com/tidwall/match v1.2.0 // indirect
	github.com/tidwall/pretty v1.2.1 // indirect
	github.com/tidwall/sjson v1.2.5 // indirect
	github.com/valyala/fastjson v1.6.10 // indirect
)

require (
	github.com/decred/dcrd/dcrec/secp256k1/v4 v4.4.1 // indirect
	github.com/eyelock/collective/adapters v0.0.0
	github.com/eyelock/collective/domain v0.0.0
	github.com/eyelock/collective/libs v0.0.0
	github.com/goccy/go-json v0.12.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/lestrrat-go/blackmagic v1.0.4 // indirect
	github.com/lestrrat-go/httpcc v1.0.1 // indirect
	github.com/segmentio/asm v1.2.1 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

replace github.com/eyelock/collective/adapters => ../../adapters

replace github.com/eyelock/collective/domain => ../../domain

replace github.com/eyelock/collective/libs => ../../libs
