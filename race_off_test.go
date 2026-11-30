//go:build !race

package jsonfmt

// raceEnabled reports whether the race detector is on. It changes how the
// runtime allocates, so allocation bounds hold only without it.
const raceEnabled = false
