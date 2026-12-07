package session

import (
	"context"
	"net/http"
)

type writeCheckKey struct{}

// WithWriteCheck returns ctx carrying check (#83): a session calls it right
// before each request that changes something goes out, after its turn and
// any wait, a CSRF retry included. When check fails, that request isn't sent
// and the session returns check's error, wrapped in ErrUnavailable.
func WithWriteCheck(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, writeCheckKey{}, check)
}

// CheckWrite runs ctx's write check, if it has one: nil when it may go out.
func CheckWrite(ctx context.Context) error {
	check, _ := ctx.Value(writeCheckKey{}).(func(context.Context) error)
	if check == nil {
		return nil
	}
	if err := check(ctx); err != nil {
		return notSentErr(err)
	}
	return nil
}

// Changes reports whether req changes something on Marktplaats.
func Changes(req *http.Request) bool {
	return req.Method != "" && req.Method != http.MethodGet && req.Method != http.MethodHead
}
