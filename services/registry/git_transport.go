package main

import (
	"errors"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"github.com/eyelock/collective/libs/outbound"
)

// Every git remote the registry talks to was typed by a member, so go-git's
// http and https transports are replaced, process-wide, with ones that use the
// outbound client. Callers also check the URL form (outbound.CheckURL), which
// keeps go-git's other transports out of reach.
func init() {
	t := githttp.NewClient(outbound.Client(0)) // bounded by each call's context
	client.InstallProtocol("http", t)
	client.InstallProtocol("https", t)
}

// isRefused reports whether err is a refused address. go-git's UnexpectedError
// does not unwrap, so it is opened here.
func isRefused(err error) bool {
	var unexpected *plumbing.UnexpectedError
	if errors.As(err, &unexpected) {
		err = unexpected.Err
	}
	return errors.Is(err, outbound.ErrRefused)
}

// fetchReason is what the member is told about a failed fetch. A refused
// address gets one fixed message, with nothing about where it leads.
func fetchReason(err error) string {
	if isRefused(err) {
		return outbound.ErrRefused.Error()
	}
	return err.Error()
}
