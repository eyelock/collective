# Jira comment webhook fixtures

Jira Cloud webhook deliveries published by other projects. None was captured by
this project.

## From jira-chat-sdk-adapter (MIT)

[atlassian/jira-chat-sdk-adapter](https://github.com/atlassian/jira-chat-sdk-adapter),
`tests/fixtures/v2`, at commit `e821c67eed123388596756a04efe236ceb6a40af`. That
repository's `sample-messages.md` says these are real payloads from a Jira Cloud
site, recorded and anonymised.

| File here | File there | Covers |
|---|---|---|
| `comment_created.json` | `comment-created-plain.json` | a plain comment |
| `comment_updated.json` | `comment-updated-mention-added.json` | the same comment, edited to add a mention |
| `comment_created_formatted.json` | `comment-created-formatted.json` | wiki markup over several lines, with a link |
| `comment_created_by_app.json` | `comment-created-by-bot.json` | an app as the author |

Copyright (c) 2026 Kyle Kincer and Copyright (c) 2026 Atlassian US, Inc. The
licence is in [LICENSE.jira-chat-sdk-adapter](LICENSE.jira-chat-sdk-adapter).

**Modified for this repository:** the files are renamed, the issue type's
`entityId` is zeroed and the comment times are rewritten in UTC. Account ids,
names, the site and the project were already placeholders.

## From the Mattermost Jira Plugin (Apache 2.0)

`comment_deleted.json` is `server/testdata/webhook-cloud-comment-deleted.json` in
[mattermost/mattermost-plugin-jira](https://github.com/mattermost/mattermost-plugin-jira),
©2017-present Mattermost, Inc., licensed under the Apache License, Version 2.0
(the text is in the repository's [LICENSE](../../../LICENSE)). It was captured in
2019, so current Jira may send fields it does not have. It is a different comment,
on another issue and site, from the files above.

**Modified for this repository:** the file is renamed and re-indented, and the
site names, account ids, person names, email addresses, avatar addresses and
project names and keys derived from a person's name are replaced with
placeholders.
