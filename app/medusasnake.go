package app

// snakePCM: das Zischen und Rasseln aus den anderen Medusa-Tönen, ohne Stimmen und Gong.
func snakePCM() []byte {
	s := newSynth(3.3, 1)
	s.tape = true
	s.hiss(0.00, 0.55, 1.30, 5200, 7400, 0.20, 0.05, 0.75, 0)
	s.hiss(0.35, 0.80, 1.45, 6800, 4300, 0.16, 0.95, 0.35, 0)
	s.hiss(0.70, 1.15, 1.60, 3600, 6200, 0.14, 0.50, 0.50, 34)
	s.hiss(1.25, 1.75, 2.75, 6400, 5000, 0.14, 0.70, 0.20, 26) // die Schwanzspitze
	return s.pcm(0.6, 1)
}
