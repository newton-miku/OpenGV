// Package desktopui implements the OpenGV desktop client user interface:
// the main window pages (devices, assistance, settings, account), session
// tools and the dialogs shown during remote assistance. It performs no
// networking itself; controllers in cmd/opengv bind its OnXxx callbacks to
// the account, session and web-invite services.
package desktopui
