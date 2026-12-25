package web

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestHTTPServerNetworkTransactionBeginner(t *testing.T) {
	pool := &pgxpool.Pool{}
	explicit := &pgxpool.Pool{}
	for _, test := range []struct {
		name   string
		server HTTPServer
		want   networkTransactionBeginner
	}{
		{name: "explicit beginner takes precedence", server: HTTPServer{dbPool: pool, txBeginner: explicit}, want: explicit},
		{name: "pool fallback", server: HTTPServer{dbPool: pool}, want: pool},
		{name: "missing dependencies", server: HTTPServer{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.server.networkTransactionBeginner(); got != test.want {
				t.Fatalf("networkTransactionBeginner() = %#v, want %#v", got, test.want)
			}
		})
	}
}
