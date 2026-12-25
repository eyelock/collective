# Jira comment webhook fixtures

`comment_created.json`, `comment_updated.json` and `comment_deleted.json` are
webhook deliveries captured from Jira Cloud sites in 2019. Current Jira may send
fields they do not have.

They come from the Mattermost Jira Plugin,
[mattermost/mattermost-plugin-jira](https://github.com/mattermost/mattermost-plugin-jira),
`server/testdata/webhook-cloud-comment-{created,updated,deleted}.json`,
©2017-present Mattermost, Inc., licensed under the Apache License, Version 2.0
(the text is in the repository's [LICENSE](../../../LICENSE)).

**Modified for this repository:** the files are renamed and re-indented, and the
site names, account ids, person names, email addresses, avatar addresses and
project names and keys derived from a person's name are replaced with
placeholders.

The created and updated captures are one comment. The deleted capture is a
different comment, on another issue and site.
