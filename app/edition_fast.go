//go:build !slow

package app

// slowEdition: die Slow-Version (go build -tags slow) lässt den Windows-Defender
// ganz in Ruhe. Sie kann keine Ausnahmen eintragen, nur alte von Medusa entfernen.
const slowEdition = false
