// Package networkstate keeps clients' copies of each network's servers,
// server groups and persistent servers in step. The controller that owns a
// network relays its numbered changes as batches and sends a pulse every five
// seconds. When the network's clients keep copies, the pulse carries a
// checksum of the network read whole. GET /v0/network-state returns a whole
// snapshot.
//
// Not promised: commits the database lost after a failover or restore may
// have been shown to clients before; while two primaries accept writes,
// nothing holds; and a copy's metrics are up to one pulse, 5 s, older than
// the controller's, whose own rule for fresh metrics stays as it is.
package networkstate
