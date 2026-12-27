package app

import _ "embed"

//go:embed deviceguide.txt
var deviceGuideText string

// showDeviceGuide zeigt die Anleitung „Daten von defekten Geräten retten".
func (a *app) showDeviceGuide() {
	a.viewText("Defektes Gerät sichern – Anleitung", deviceGuideText)
}
