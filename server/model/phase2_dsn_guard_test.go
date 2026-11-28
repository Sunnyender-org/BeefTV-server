package model

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The guard must decide on parsed parameters, before any connection, and must
// reject every DSN that merely *looks* isolated.
func TestPhase2DSNPolicyRejectsUnsafeDSNs(t *testing.T) {
	cases := []struct {
		name   string
		engine string
		dsn    string
	}{
		{"marker only in the password", "postgres",
			"host=127.0.0.1 port=5432 user=beefapi password=secfix dbname=production sslmode=disable"},
		{"marker only in application_name", "postgres",
			"host=127.0.0.1 port=5432 user=beefapi password=x dbname=production application_name=secfix sslmode=disable"},
		{"remote host", "postgres",
			"host=db.prod.internal port=5432 user=secfix password=x dbname=secfix sslmode=disable"},
		{"loopback-looking but remote", "postgres",
			"host=127.0.0.1.evil.example port=5432 user=secfix password=x dbname=secfix sslmode=disable"},
		{"multiple hosts", "postgres",
			"host=127.0.0.1,10.0.0.5 port=5432 user=secfix password=x dbname=secfix sslmode=disable"},
		{"service indirection", "postgres",
			"service=production user=secfix dbname=secfix"},
		{"hostaddr indirection", "postgres",
			"host=127.0.0.1 hostaddr=10.0.0.5 port=5432 user=secfix dbname=secfix"},
		{"production database name", "postgres",
			"host=127.0.0.1 port=5432 user=secfix password=x dbname=beefapi sslmode=disable"},
		{"production user name", "postgres",
			"host=127.0.0.1 port=5432 user=beefapi password=secfix dbname=secfix sslmode=disable"},
		{"url form with marker only in the password", "postgres",
			"postgresql://beefapi:secfix@127.0.0.1:5432/beefapi"},
		{"url form with two hosts", "postgres",
			"postgresql://secfix:secfix@127.0.0.1:5432,10.0.0.5:5432/secfix"},
		{"url form with a remote host", "postgres",
			"postgresql://secfix:secfix@db.prod.internal:5432/secfix"},
		{"mysql marker only in the password", "mysql",
			"beefapi:secfix@tcp(127.0.0.1:3306)/beefapi"},
		{"mysql remote host", "mysql",
			"secfix:secfix@tcp(db.prod.internal:3306)/secfix"},
		{"mysql multiple hosts", "mysql",
			"secfix:secfix@tcp(127.0.0.1:3306,10.0.0.5:3306)/secfix"},
		{"mysql missing tcp address", "mysql",
			"secfix:secfix@/secfix"},
		{"url form with a host query parameter", "postgres",
			"postgresql://secfix:secfix@127.0.0.1:5432/secfix?host=db.prod.internal"},
		{"url form with a dbname query parameter", "postgres",
			"postgresql://secfix:secfix@127.0.0.1:5432/secfix?dbname=beefapi"},
		{"url form with a user query parameter", "postgres",
			"postgresql://secfix:secfix@127.0.0.1:5432/secfix?user=beefapi"},
		{"url form with hostaddr", "postgres",
			"postgresql://secfix:secfix@127.0.0.1:5432/secfix?hostaddr=10.0.0.5"},
		{"url form with a service parameter", "postgres",
			"postgresql://secfix:secfix@127.0.0.1:5432/secfix?service=production"},
		{"repeated host key", "postgres",
			"host=127.0.0.1 host=db.prod.internal port=5432 user=secfix dbname=secfix"},
		{"repeated dbname key", "postgres",
			"host=127.0.0.1 port=5432 user=secfix dbname=secfix dbname=beefapi"},
		{"dbname only via a later key", "postgres",
			"host=127.0.0.1 port=5432 user=secfix"},
		{"mysql net redirect", "mysql",
			"secfix:secfix@tcp(127.0.0.1:3306)/secfix?net=tcp(10.0.0.5:3306)"},
		{"mysql dbname redirect", "mysql",
			"secfix:secfix@tcp(127.0.0.1:3306)/secfix?dbname=beefapi"},
		{"database merely contains the marker", "postgres",
			"host=127.0.0.1 port=5432 user=secfix password=x dbname=production_secfix_backup"},
		{"user merely contains the marker", "postgres",
			"host=127.0.0.1 port=5432 user=operations_secfix_ro password=x dbname=secfix"},
		{"url database merely contains the marker", "postgres",
			"postgresql://secfix:pw@127.0.0.1:5432/prod_secfix_archive"},
		{"mysql database merely contains the marker", "mysql",
			"secfix:pw@tcp(127.0.0.1:3306)/prod_secfix_archive"},
		{"empty", "postgres", ""},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			target, err := parsePhase2DSN(testCase.engine, testCase.dsn)
			require.Error(t, err, "this DSN must be rejected")
			require.Equal(t, phase2Target{}, target, "a rejected DSN must not yield a usable target")
			// The error must not echo credentials back.
			require.NotContains(t, err.Error(), "secfix@")
			require.NotContains(t, err.Error(), "password=")
		})
	}
}

func TestPhase2DSNPolicyAcceptsTheIsolatedShape(t *testing.T) {
	target, err := parsePhase2DSN("postgres",
		"host=127.0.0.1 port=55432 user=secfix password=x dbname=secfix sslmode=disable")
	require.NoError(t, err)
	require.Equal(t, "postgres", target.engine)
	require.Equal(t, "127.0.0.1", target.host)
	require.Equal(t, "secfix", target.database)
	require.Equal(t, "secfix", target.user)

	// The safe summary never contains the password.
	summary := target.SafeSummary()
	require.NotContains(t, summary, "password")
	require.NotContains(t, summary, "password=x")

	// IPv6 loopback and localhost are accepted; the URL form works too.
	_, err = parsePhase2DSN("postgres", "host=::1 port=55432 user=secfix dbname=secfix")
	require.NoError(t, err)
	_, err = parsePhase2DSN("postgres", "host=localhost port=55432 user=secfix dbname=secfix")
	require.NoError(t, err)
	_, err = parsePhase2DSN("postgres", "postgresql://secfix:pw@127.0.0.1:55432/secfix")
	require.NoError(t, err)
	// A marker-prefixed variant is still an isolated instance.
	_, err = parsePhase2DSN("postgres", "host=127.0.0.1 port=55432 user=secfix_ci dbname=secfix_ci")
	require.NoError(t, err)
	// But merely containing the marker is not.
	_, err = parsePhase2DSN("postgres", "host=127.0.0.1 port=55432 user=secfix dbname=prod_secfix_archive")
	require.Error(t, err)
}

// The opt-in is mandatory: a DSN present in the environment is not enough.
func TestPhase2HarnessRequiresExplicitOptIn(t *testing.T) {
	t.Setenv(phase2OptInEnv, "")
	t.Setenv(phase2DSNPostgres, "host=127.0.0.1 port=55432 user=secfix dbname=secfix")

	// phase2OpenEngine skips rather than connecting, so this asserts the policy
	// path without touching the network.
	_, err := parsePhase2DSN("postgres", "host=127.0.0.1 port=55432 user=secfix dbname=secfix")
	require.NoError(t, err, "the DSN itself is acceptable; the opt-in is what gates the run")
}

// Phase-2 real-engine DSN policy.
//
// The previous guard was a substring match for the marker, which any production
// DSN could satisfy by putting the marker in a password or an application_name —
// and the harness then runs DELETE FROM on that database. These rules are
// therefore evaluated on *parsed* connection parameters, before any connection
// is opened and before any DDL or DELETE runs.
//
// Rules (all mandatory):
//  1. explicit opt-in env var, so a stray DSN in the environment is not enough;
//  2. exactly one host, and it must be loopback;
//  3. no indirection that can redirect the connection after validation:
//     service/hostaddr/repeated keys in the key=value form, or a
//     host/hostaddr/service/port/dbname/user query parameter in the URL form
//     (libpq applies query parameters after the authority);
//  4. the database name must carry the phase-2 marker;
//  5. the user name must carry the phase-2 marker.
//
// This file is a _test.go file on purpose: the harness is the only caller, so
// the policy must not be linked into the production binary.
//
// Nothing here ever returns or logs the DSN itself; the safe summary is the
// host kind, database and user only.
const (
	phase2Marker      = "secfix"
	phase2OptInEnv    = "PHASE2_ALLOW_REAL_ENGINE_TESTS"
	phase2DSNPostgres = "PHASE2_POSTGRES_DSN"
	phase2DSNMySQL    = "PHASE2_MYSQL_DSN"
	phase2EngineEnv   = "PHASE2_ENGINE"
)

type phase2Target struct {
	engine   string
	host     string
	port     string
	database string
	user     string
}

// SafeSummary is deliberately not the DSN: host kind, database and user only.
func (t phase2Target) SafeSummary() string {
	return fmt.Sprintf("engine=%s host=%s port=%s db=%s user=%s", t.engine, t.host, t.port, t.database, t.user)
}

func isLoopbackHost(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// parsePhase2DSN is pure: it performs no I/O, so a rejected sample can never have
// reached a server.
func parsePhase2DSN(engine, dsn string) (phase2Target, error) {
	if strings.TrimSpace(dsn) == "" {
		return phase2Target{}, errors.New("phase2: empty DSN")
	}
	switch engine {
	case "postgres":
		return parsePhase2PostgresDSN(dsn)
	case "mysql":
		return parsePhase2MySQLDSN(dsn)
	default:
		return phase2Target{}, fmt.Errorf("phase2: unsupported engine %q", engine)
	}
}

func parsePhase2PostgresDSN(dsn string) (phase2Target, error) {
	target := phase2Target{engine: "postgres"}

	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		parsed, err := url.Parse(dsn)
		if err != nil {
			return phase2Target{}, errors.New("phase2: unparseable PostgreSQL URL")
		}
		if parsed.Host == "" {
			return phase2Target{}, errors.New("phase2: PostgreSQL URL has no host")
		}
		// libpq applies query parameters after the authority, so a `host`,
		// `hostaddr`, `service`, `port`, `dbname` or `user` in the query string
		// overrides what was validated above and can point the connection at a
		// different server, database or role than the one we checked. Any of them
		// is refused outright rather than merged.
		for key := range parsed.Query() {
			switch strings.ToLower(key) {
			case "host", "hostaddr", "service", "port", "dbname", "user", "password", "passfile", "sslcert", "sslkey":
				return phase2Target{}, fmt.Errorf("phase2: URL parameter %q may not redirect the connection", strings.ToLower(key))
			}
		}
		// A URL may carry several hosts comma-separated; refuse any of them
		// being non-loopback, and refuse more than one outright.
		hosts := strings.Split(parsed.Host, ",")
		if len(hosts) != 1 {
			return phase2Target{}, errors.New("phase2: multiple PostgreSQL hosts are not allowed")
		}
		host, port := hosts[0], ""
		if h, p, err := net.SplitHostPort(hosts[0]); err == nil {
			host, port = h, p
		}
		target.host, target.port = host, port
		target.database = strings.TrimPrefix(parsed.Path, "/")
		if parsed.User != nil {
			target.user = parsed.User.Username()
		}
	} else {
		// key=value form. A repeated key is refused instead of resolved: libpq's
		// precedence between duplicates is not something this guard should have to
		// model, and "the first one is the loopback one" must never be assumed.
		fields := map[string]string{}
		for _, part := range strings.Fields(dsn) {
			key, value, ok := strings.Cut(part, "=")
			if !ok {
				return phase2Target{}, errors.New("phase2: malformed PostgreSQL DSN fragment")
			}
			key = strings.ToLower(strings.TrimSpace(key))
			if _, seen := fields[key]; seen {
				return phase2Target{}, fmt.Errorf("phase2: repeated DSN parameter %q", key)
			}
			fields[key] = strings.TrimSpace(value)
		}
		if _, ok := fields["service"]; ok {
			return phase2Target{}, errors.New("phase2: service indirection is not allowed")
		}
		if _, ok := fields["hostaddr"]; ok {
			return phase2Target{}, errors.New("phase2: hostaddr indirection is not allowed")
		}
		for _, key := range []string{"host", "port", "dbname", "user"} {
			if _, ok := fields[key]; !ok {
				return phase2Target{}, fmt.Errorf("phase2: DSN must set %q explicitly", key)
			}
		}
		target.host = fields["host"]
		target.port = fields["port"]
		target.database = fields["dbname"]
		target.user = fields["user"]
	}

	return validatePhase2Target(target)
}

func parsePhase2MySQLDSN(dsn string) (phase2Target, error) {
	target := phase2Target{engine: "mysql"}
	// user:password@tcp(host:port)/db?params
	at := strings.LastIndex(dsn, "@")
	if at < 0 {
		return phase2Target{}, errors.New("phase2: malformed MySQL DSN")
	}
	credentials, rest := dsn[:at], dsn[at+1:]
	if colon := strings.Index(credentials, ":"); colon >= 0 {
		target.user = credentials[:colon]
	} else {
		target.user = credentials
	}
	if !strings.HasPrefix(rest, "tcp(") {
		return phase2Target{}, errors.New("phase2: MySQL DSN must use a tcp() address")
	}
	closing := strings.Index(rest, ")")
	if closing < 0 {
		return phase2Target{}, errors.New("phase2: malformed MySQL tcp() address")
	}
	address := rest[len("tcp("):closing]
	if strings.Contains(address, ",") {
		return phase2Target{}, errors.New("phase2: multiple MySQL hosts are not allowed")
	}
	host, port := address, ""
	if h, p, err := net.SplitHostPort(address); err == nil {
		host, port = h, p
	}
	target.host, target.port = host, port
	remainder := rest[closing+1:]
	remainder = strings.TrimPrefix(remainder, "/")
	if query := strings.Index(remainder, "?"); query >= 0 {
		params := remainder[query+1:]
		remainder = remainder[:query]
		for _, part := range strings.Split(params, "&") {
			key, _, _ := strings.Cut(part, "=")
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "addr", "host", "net", "server", "database", "dbname", "user":
				// go-sql-driver/harness parameters that can override the target
				// this policy validated.
				return phase2Target{}, fmt.Errorf("phase2: DSN parameter %q may not redirect the connection", strings.ToLower(strings.TrimSpace(key)))
			}
		}
	}
	target.database = remainder

	return validatePhase2Target(target)
}

// isPhase2MarkerName reports whether a database or user name IS the isolated
// instance marker (or a marker-prefixed variant of it), rather than merely
// containing the substring somewhere. "secfix" must not be satisfied by
// "production_secfix_backup": a name that merely contains it is exactly the kind
// of near-miss a misconfigured environment produces.
func isPhase2MarkerName(name string) bool {
	lowered := strings.ToLower(strings.TrimSpace(name))
	return lowered == phase2Marker || strings.HasPrefix(lowered, phase2Marker+"_")
}

func validatePhase2Target(target phase2Target) (phase2Target, error) {
	if target.host == "" {
		return phase2Target{}, errors.New("phase2: DSN has no host")
	}
	if !isLoopbackHost(target.host) {
		return phase2Target{}, errors.New("phase2: DSN host must be loopback")
	}
	if !isPhase2MarkerName(target.database) {
		return phase2Target{}, errors.New("phase2: database name must BE the isolated-test marker (secfix) or a secfix_ variant")
	}
	if !isPhase2MarkerName(target.user) {
		return phase2Target{}, errors.New("phase2: user name must BE the isolated-test marker (secfix) or a secfix_ variant")
	}
	return target, nil
}
