//go:build race

package schema

// raceDetector is set in race builds, where sync.Pool drops what it holds at random, so regexp
// allocates the matchers it would otherwise reuse.
const raceDetector = true
