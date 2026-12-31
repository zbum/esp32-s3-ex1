// Package sensorguard decides when a sensor has stopped delivering real
// measurements and its bus should be re-initialized.
package sensorguard

const (
	// failLimit is how many consecutive bad samples trigger the first
	// recovery (10 s at 1 Hz).
	failLimit = 10
	// retryEvery spaces out further recoveries while the sensor stays bad.
	retryEvery = 60
	// staleLimit is how many consecutive bit-identical samples count as a
	// frozen sensor. The AHT20 resolves 20 bits, far below its own noise, so
	// a live one never repeats itself for a minute.
	staleLimit = 60
)

// Guard tracks the health of one sensor. The zero value is ready to use.
type Guard struct {
	fails int
	same  int
	last  uint64
	seen  bool
}

// Fresh records a successful read and reports whether the reading is live.
// raw must be the unrounded sensor output. A read that keeps returning the
// same bits is stale: the AHT20 driver ignores a failed trigger command and
// then returns the previous measurement without an error.
func (g *Guard) Fresh(raw uint64) bool {
	if g.seen && raw == g.last {
		if g.same < staleLimit {
			g.same++
		}
		return g.same < staleLimit
	}
	g.last, g.seen, g.same = raw, true, 0
	return true
}

// Good records a usable sample.
func (g *Guard) Good() { g.fails = 0 }

// Bad records an unusable sample and reports whether to recover the bus now.
func (g *Guard) Bad() bool {
	g.fails++
	return g.fails >= failLimit && (g.fails-failLimit)%retryEvery == 0
}
