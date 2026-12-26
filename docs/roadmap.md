To suggest something, open a [discussion on GitHub](https://github.com/darrenburns/posting/discussions/).

## Not yet in Posting 3

These Posting 2 features haven't been brought across yet.

- Pre-request and post-response scripts (requests keep their scripts, but they aren't run)
- Live reloading of theme files, and X resources themes
- Custom syntax highlighting and method colours in theme files

## Longer term

- Transparent background support (experimentation)
- In-app information about headers, and quickly opening MDN links for them
- Jump mode 2-stage jump - if you press shift+[jump target key], then it'll jump to the target and then show a secondary overlay of available targets within that section
- Translating to other languages
    - I'd like to support e.g. Chinese, but need to investigate how that would render with double width characters in the terminal.
- Request tagging: the ability to add tags to requests, and filter by tag
- Making it clear which HTTP headers are set automatically
- Collection switcher
- Add rotating logging
- Create a `_template.posting.yaml` file for request templates
- Adding test framework
- Cookie editor

## Completed

- WebSocket connections with a live message log
- Searching in response bodies
- Asking before closing a tab that has unsaved changes
- SSE responses with a live event log, payload inspection and history
- Multipart form bodies and file uploads
- Request tabs, with a preview tab for browsing the collection
- Layered environments: `posting.env`, `<name>.env` and `.local.env` files
- Environment switcher, remembered per collection

??? more "Show more completed features"

    - Viewing and overriding the loaded variables in a popup
    - Variable autocompletion and highlighting in inputs and text areas
    - Showing the active environment in the header
    - Request timing (trace) in the Response panel and history
    - Request and response history, kept per collection
    - Filtering the collection by name, folder and method
    - Manually resize sections (sidebar, request, response)
    - Reloading requests when they change on disk
    - A footer that shows the keys for whatever has focus
    - Import from OpenAPI, Postman and Bruno
    - Export as curl, with or without variables filled in
    - Path parameters
    - Adjustable spacing in the UI via config file
    - Don't require user to type `http://` or `https://` in URL field
    - Editing key/value rows inline
    - Keymaps
    - Parse cURL commands
    - Watching environment files for changes & updating the UI
    - Basic, Digest and Bearer token auth
    - OAuth 2.0: authorization code with PKCE, client credentials, refresh and OS credential storage
    - Duplicate and delete requests from the tree
    - Colour-coding for request methods
    - Enabling and disabling rows in tables
    - Custom themes, loaded from the theme directory
    - Specify certificates via config
    - Encrypted client certificate keys (`ssl.password`)
    - Undo and redo in text inputs and text areas
