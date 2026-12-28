'use strict'

// The run view's Open in editor link, in exactly the shape the dashboard
// writes it. The session host ends .cloudfield on servers before the rename and
// .cloudfield after it; both stay allowed.
const EDITOR_LINK = /^(?:(?:vscode|cursor):\/\/vscode-remote\/ssh-remote\+|zed:\/\/ssh\/)[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.(?:cloudfield|cloudfield)\/workspace$/

module.exports = { EDITOR_LINK }
