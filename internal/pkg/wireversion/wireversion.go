// Package wireversion carries the agentre ↔ agentred wire protocol version
// this build speaks, and decides whether a peer's version is the same one.
//
// The version number itself is not this package's to choose: it belongs to the
// protocol module github.com/agentre-hub/agentre/pkg/wire, where it is
// declared on the schema itself; Protocol below simply reads it. What lives
// here is the host's side of the handshake — the comparison, and the sentence
// a rejected peer is told.
package wireversion

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/agentre-hub/agentre/pkg/wire/protocolversion"
)

// Protocol is the wire protocol version this build speaks and advertises in
// every handshake.
//
// There is nothing here to keep in sync: bump the option in
// pkg/wire/proto/agentre/wire/wire.proto, regenerate, and every consumer that
// imports the module moves with it.
var Protocol = protocolversion.Protocol()

// Match reports whether a peer speaks this build's protocol version.
//
// The comparison is equality and nothing else. The desktop and agentred are
// two independently deployed binaries, so version skew is a routine failure
// mode rather than something to negotiate around: both ends carry the same
// generated schema or they cannot read each other's conventions off the
// frames at all, so a different peer is turned away at the handshake instead
// of being given a downgrade branch.
//
// proto3 gives an absent string field the same zero value as an explicitly
// empty one, so a peer that leaves the field out is indistinguishable from one
// that sends an empty string; both differ from Protocol and are rejected. This
// is why the check cannot be written as `peer != "" && peer != Protocol`.
func Match(peerProtocol string) bool { return peerProtocol == Protocol }

// Reject explains why a peer-reported protocol version is not accepted, or
// returns "" when it is. Both sides of a handshake render the same sentence
// from here: the desktop wraps it in its own sentinel, the daemon puts it on
// the wire as rpcerror.CodeProtocolVersion.
func Reject(peerProtocol string) string {
	if Match(peerProtocol) {
		return ""
	}
	return Rejection(peerProtocol, Protocol)
}

// Rejection is the sentence a build speaking selfProtocol refuses a peer speaking
// peerProtocol with — Reject is this build saying it.
//
// It names both versions and asks for the same one, and says nothing about
// which side is older or which side to upgrade: the two binaries are deployed
// independently, and the refusing side is in no position to know.
//
// A peer that does not speak this protocol at all reports no version; the
// sentence then names only this build's.
func Rejection(peerProtocol, selfProtocol string) string {
	if peerProtocol == "" {
		return fmt.Sprintf("peer reported no wire protocol version; this build speaks %q, and both sides must use the same version", selfProtocol)
	}
	return fmt.Sprintf("peer speaks wire protocol version %q, this build speaks %q; both sides must use the same version", peerProtocol, selfProtocol)
}

var rejectionRE = regexp.MustCompile(`peer speaks wire protocol version ("(?:[^"\\]|\\.)*"), this build speaks ("(?:[^"\\]|\\.)*")`)

// ParseRejection reads back the two versions of a Rejection sentence: peer is
// the version the refused side presented, self the refusing build's own. A
// sentence it does not recognize yields ok=false — it is not guessed at. It lives
// beside Rejection so the sentence and its reader cannot drift apart.
func ParseRejection(reason string) (peer, self string, ok bool) {
	m := rejectionRE.FindStringSubmatch(reason)
	if m == nil {
		return "", "", false
	}
	peer, err1 := strconv.Unquote(m[1])
	self, err2 := strconv.Unquote(m[2])
	if err1 != nil || err2 != nil {
		return "", "", false
	}
	return peer, self, true
}
