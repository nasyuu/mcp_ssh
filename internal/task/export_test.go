package task

import "fmt"

// setDeterministicIDs makes new tasks receive sequential ids starting at
// "t-000000000001" until the cleanup runs.
func setDeterministicIDs(next *int) (restore func()) {
	prev := idGen
	idGen = func() ID {
		*next++
		return ID(fmt.Sprintf("t-%012x", *next))
	}
	return func() { idGen = prev }
}
