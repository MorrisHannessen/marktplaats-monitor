// Package session acts as a signed-in Marktplaats user (#74, #75).
//
// A Session sends requests with an account's cookies, keeps the cookies
// Marktplaats rotates, and turns a logged-out or blocked answer into a status
// (needs_login, blocked) the store keeps. The Manager hands them out per
// account; the Keeper keeps unused sessions alive with a light read. The
// session itself (State) is sealed by the store and never printed.
//
// testdata holds the requests and answers found in #73
// (docs/BUYER-SESSION.md); the fake in the tests serves them.
package session
