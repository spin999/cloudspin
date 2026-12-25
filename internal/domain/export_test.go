package domain

// Transitions exposes the lifecycle table to the tests of this package.
func Transitions() map[Operation]map[State][]State { return transitions }
