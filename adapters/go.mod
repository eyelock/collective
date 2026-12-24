module github.com/eyelock/collective/adapters

go 1.26.0

require (
	github.com/emersion/go-imap/v2 v2.0.0-beta.10
	github.com/eyelock/collective/domain v0.0.0
	github.com/teambition/rrule-go v1.8.2
	golang.org/x/text v0.45.0
)

require (
	github.com/emersion/go-message v0.18.2 // indirect
	github.com/emersion/go-sasl v0.0.0-20241020182733-b788ff22d5a6 // indirect
)

replace github.com/eyelock/collective/domain => ../domain
