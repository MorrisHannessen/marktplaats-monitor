package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestOpenDatabases(t *testing.T) {
	const password = "s3cret-pw"
	tests := []struct {
		name        string
		postgresURL string
		mongoURL    string
		wantErr     string
	}{
		{name: "nothing configured"},
		{
			name:        "invalid postgres url",
			postgresURL: "postgres://monitor:" + password + "@localhost:notaport/monitor",
			wantErr:     "parse DATABASE_URL",
		},
		{
			name:        "unreachable postgres",
			postgresURL: "postgres://monitor:" + password + "@127.0.0.1:1/monitor?sslmode=disable&connect_timeout=1",
			wantErr:     "connect postgres",
		},
		{
			name:     "invalid mongo url",
			mongoURL: "mongodb://monitor:" + password + "@localhost:27017/?connectTimeoutMS=soon",
			wantErr:  "open mongodb",
		},
		{
			name:     "unreachable mongo",
			mongoURL: "mongodb://monitor:" + password + "@127.0.0.1:1/?authSource=monitor",
			wantErr:  "connect mongodb",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			dbs, err := OpenDatabases(ctx, tt.postgresURL, tt.mongoURL, "")
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("OpenDatabases() error = %v", err)
				}
				if dbs.Postgres != nil || dbs.Mongo != nil {
					t.Fatalf("OpenDatabases() connected without a URL: %+v", dbs)
				}
				if err := dbs.Close(); err != nil {
					t.Fatalf("Close() error = %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("OpenDatabases() error = nil, want %q (Close() = %v)", tt.wantErr, dbs.Close())
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("OpenDatabases() error = %q, want it to contain %q", err, tt.wantErr)
			}
			if strings.Contains(err.Error(), password) {
				t.Errorf("OpenDatabases() error leaks the password: %q", err)
			}
		})
	}
}
