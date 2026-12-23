module github.com/eyelock/collective/tools/rewrap-root-key

go 1.26.0

require (
	github.com/eyelock/collective/libs v0.0.0
	github.com/google/uuid v1.6.0
	github.com/jackc/pgx/v5 v5.13.0
)

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	golang.org/x/text v0.45.0 // indirect
)

replace github.com/eyelock/collective/libs => ../../libs
