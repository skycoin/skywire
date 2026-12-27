// Package services pkg/services/neighbors.go c3-vis-appsvc
//
// Services in one process read each other's records directly. The host hands each
// NeighborsUser a Neighbors before Run.
package services

// Neighbors finds the other services running in the same process.
type Neighbors interface {
	// NeighborByType returns the running service of svcType, or nil. A service under its own key
	// may restart, so ask on each use and do not keep it.
	NeighborByType(svcType string) Service
}

// NeighborsUser is a service that reads its neighbors' records.
type NeighborsUser interface {
	NeighborsSet(n Neighbors)
}

// NeighborsSetFor hands n to svc when svc reads its neighbors.
func NeighborsSetFor(svc Service, n Neighbors) {
	if u, ok := svc.(NeighborsUser); ok {
		u.NeighborsSet(n)
	}
}
