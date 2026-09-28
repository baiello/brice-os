package static

import _ "embed"

//go:embed theme.css
var ThemeCSS []byte

//go:embed app.css
var AppCSS []byte

//go:embed shell.css
var ShellCSS []byte

//go:embed shell.js
var ShellJS []byte

//go:embed task-assist.js
var TaskAssistJS []byte

//go:embed favicon.svg
var FaviconSVG []byte
