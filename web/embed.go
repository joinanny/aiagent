// Package web holds the browser UI for AI Agent World, embedded into the
// binary so the service ships as a single file with no asset directory to
// deploy or to get out of step with the code.
package web

import "embed"

// FS is the UI tree: index.html, app.js, i18n.js, i18n_ja.js, i18n_ru.js, i18n_zh.js, guide.js, guide/ (the usage page per language),
// relay/relay-client.js and relay/relay-ui.js (the "Relay (test)" client, slice W2), styles.css, assets/, fonts/ and preview/ (the shell of a room's page, on
// its own host).
//
// The fonts are embedded rather than loaded from Google's CDN so the page
// keeps working on a machine with no route to the internet, and so that
// opening it does not tell a third party who is using the service.
//
//go:embed all:assets all:fonts all:docs all:preview index.html app.js i18n.js i18n_ja.js i18n_ru.js i18n_zh.js all:guide guide.js styles.css manifest.webmanifest relay/relay-client.js relay/relay-ui.js
var FS embed.FS
