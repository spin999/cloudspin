// Package domain holds getSpin's shared types and the rules about them: what a valid
// configuration, artifact, plan or approval is, and which steps a deployment may take.
//
// It performs no I/O and imports only the standard library, so every other package can
// depend on it. Both people working on getSpin review every change here.
package domain
