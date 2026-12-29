'use strict'

// The run view's Open in editor link, in exactly the shape the dashboard
// writes it.
const EDITOR_LINK = /^(?:(?:vscode|cursor):\/\/vscode-remote\/ssh-remote\+|zed:\/\/ssh\/)[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.cloudfield\/workspace$/

module.exports = { EDITOR_LINK }
