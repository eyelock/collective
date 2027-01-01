package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
)

// cmdForum — discussion forums (FR51): list forums, show a forum + its threads,
// and start a discussion. Reaches the gateway via the concierge proxy.
//
//	collective forum list
//	collective forum show <forum_id>
//	collective forum start <forum_id> -topic "..." -text "..."
func cmdForum(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: collective forum <list|show|start> …")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		if err := noArgs("forum list", rest); err != nil {
			return err
		}
		req, _ := http.NewRequest("GET", conciergeURL()+"/v1/forums", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		return doAndPrint(req)
	case "show":
		rest, err := plainArgs("forum show", rest, 1, 1, "usage: collective forum show <forum_id>")
		if err != nil {
			return err
		}
		req, _ := http.NewRequest("GET", conciergeURL()+"/v1/forums/"+url.PathEscape(rest[0]), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		return doAndPrint(req)
	case "start":
		fs := flag.NewFlagSet("forum start", flag.ContinueOnError)
		topic := fs.String("topic", "", "discussion topic")
		text := fs.String("text", "", "opening message")
		pos, err := parseArgs(fs, rest, 1, 1, "usage: collective forum start <forum_id> -topic \"...\" -text \"...\"")
		if err != nil {
			return err
		}
		forumID := pos[0]
		body, _ := json.Marshal(map[string]string{"topic": *topic, "text": *text})
		req, _ := http.NewRequest("POST", conciergeURL()+"/v1/forums/"+url.PathEscape(forumID)+"/discussions", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		return doAndPrint(req)
	default:
		return fmt.Errorf("unknown forum subcommand: %s", sub)
	}
}

// cmdDiscussion — view a discussion thread + post a message into it.
//
//	collective discussion show <discussion_id>
//	collective discussion post <discussion_id> -text "...  @mention an agent to bring it in"
func cmdDiscussion(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: collective discussion <show|post> <discussion_id> …")
	}
	token, err := loadToken()
	if err != nil {
		return err
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "show":
		pos, err := plainArgs("discussion show", rest, 1, 1, "usage: collective discussion show <discussion_id>")
		if err != nil {
			return err
		}
		req, _ := http.NewRequest("GET", conciergeURL()+"/v1/discussions/"+url.PathEscape(pos[0]), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		return doAndPrint(req)
	case "post":
		fs := flag.NewFlagSet("discussion post", flag.ContinueOnError)
		text := fs.String("text", "", "message body")
		pos, err := parseArgs(fs, rest, 1, 1, "usage: collective discussion post <discussion_id> -text \"...\"")
		if err != nil {
			return err
		}
		body, _ := json.Marshal(map[string]string{"text": *text})
		req, _ := http.NewRequest("POST", conciergeURL()+"/v1/discussions/"+url.PathEscape(pos[0])+"/messages", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		return doAndPrint(req)
	default:
		return fmt.Errorf("unknown discussion subcommand: %s", sub)
	}
}
