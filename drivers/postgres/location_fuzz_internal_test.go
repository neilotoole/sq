package postgres

import (
	"crypto/tls"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// FuzzOverride_Reading checks that if sq changes the database or timeout of a URL, the
// result has the login, hosts and params that pgx reads from the original, other than
// for the URLs that wantReading describes. Otherwise, sq could send the password to the
// wrong host.
func FuzzOverride_Reading(f *testing.F) {
	for _, tc := range loccorpus.Cases() {
		f.Add(tc.Location)
	}
	for _, seed := range []string{
		"postgres://alice:pw?x=y@h/d",
		"postgres://alice:12?x=y@h1:1,h2:2/d?application_name=a",
		"postgres://alice:12?user=x@h/d",
		"postgres://alice:12?USER=x@h/d",
		"postgres://alice:pw?port=5&x=y@h/d",
		"postgres://alice:2024?Winter@h/d?sslmode=disable&application_name=a",
		"postgres://alice:12?a=b&Winter@h/d?sslmode=disable&application_name=a",
		"postgres://alice:pw@h?application_name=a@b",
		"postgres://alice:p@ss@h/d?connect_timeout=3",
		"postgres://alice:pw@h1,x@h2/d",
		"postgres://alice:p@%2Ftmp@h/d",
		"postgres://localhost:5432?user=alice&password=p@ss/d",
		"postgres://localhost?user=alice&&password=p@ss&connect_timeout=5&",
		"postgres://localhost?app.tag=p@ss",
		"postgres://[::1]:5432?options=-cb%3D1@x",
		"postgres://alice:p@ss@h/d?search_path=a",
		"postgres://?=@&connect_timeout=",
		"postgres://h?connect_timeout=3 @x",
		"postgres://h:5432?search_path=%2F @x/d",
		"postgres://h:5432?dbname=a=b&password=p@ss",
		"postgres://h:5432?user=alice&password=ab&c@ss",
		"postgres://alice:12,x?password=s3cret@h/d",
		"postgres://alice:%2C?port=5432&user=y@h/d",
		"postgres://alice#1:12?user=y@h/d",
		"postgres://alice:2024?password=ab\tc@h/d",
		"postgres://alice:12?password=a#b\tc@h/d",
		"postgres://alice:pw@h/d?sslmode=verify-full&require_auth=scram-sha-256&channel_binding=disable",
		"postgres://h/d?host=a@b",
		"postgres:// alice:p%40ss@h/ d ?search_path=a&dbname=x",
	} {
		f.Add(seed)
	}
	loccorpus.Setup(f)

	f.Fuzz(func(t *testing.T, text string) {
		plain, err := pgconn.ParseConfig(text)
		if err != nil || !location.IsPostgresURL(text) {
			return
		}
		reading, ok := wantReading(text)
		clarified, clarifiedErr := pgconn.ParseConfig(reading)

		const db = "new db"
		if plain.Database == db {
			return
		}
		for _, tc := range []struct {
			catalog, schema string
			timeout         time.Duration
			setTimeout      bool
		}{
			{catalog: db},
			{catalog: db, schema: "s"},
			{catalog: db, schema: "s", setTimeout: true},
			{timeout: 7 * time.Second, setTimeout: true},
			{catalog: db, schema: "s", timeout: 7 * time.Second, setTimeout: true},
			{catalog: plain.Database}, // At most, this removes the search_path.
		} {
			want, wantErr := clarified, clarifiedErr
			changed := tc.catalog != plain.Database || tc.setTimeout
			if !changed {
				want, wantErr = plain, nil
			}
			cfg, err := getPoolConfig(&source.Source{
				Location: location.ParseLiteral(drivertype.Pg, text),
				Catalog:  tc.catalog,
				Schema:   tc.schema,
				Options:  options.Options{driver.OptConnOpenTimeout.Key(): tc.timeout},
			}, tc.setTimeout)
			if changed && !ok {
				require.ErrorContains(t, err, "can't tell login from host")
				continue
			}
			if wantErr != nil && tc.setTimeout && err == nil {
				// sq replaces a timeout that isn't valid.
				require.ErrorContains(t, wantErr, "invalid connect_timeout")
				continue
			}
			if wantErr != nil || !slices.ContainsFunc(hostsOf(want), isHost) {
				require.Error(t, err)
				continue
			}
			require.NoError(t, err)

			got := &cfg.ConnConfig.Config
			require.Equal(t, want.User, got.User)
			require.Equal(t, want.Password, got.Password)
			require.Equal(t, hostsOf(want), hostsOf(got))
			require.Equal(t, securityOf(want), securityOf(got))
			if tc.catalog == "" {
				require.Equal(t, want.Database, got.Database)
			} else {
				require.Equal(t, tc.catalog, got.Database)
			}
			if tc.setTimeout {
				require.Equal(t, tc.timeout, got.ConnectTimeout)
			} else {
				require.Equal(t, want.ConnectTimeout, got.ConnectTimeout)
			}
			if tc.catalog == "" || tc.schema != "" { // Otherwise, sq removes the search_path.
				require.Equal(t, want.RuntimeParams, got.RuntimeParams)
			}
		}
	})
}

// paramsURL matches a URL that has no login if the text before the first "?" is a list of
// hosts. The groups are the scheme, that text, the params before the one that has the
// first "@", and the rest.
var paramsURL = regexp.MustCompile(`(?s)^(postgres(?:ql)?://)([^/?@]*)\?((?:[^/@&]*&)*)([^/@&]*@.*)$`)

// rawAtURL matches a URL with an "@" in its hosts, as pgx reads them. The groups are the
// text before the last such "@", and the rest.
var rawAtURL = regexp.MustCompile(`(?s)^(postgres(?:ql)?://[^/@]*@[^/?]*)(@[^/?@]*(?:[/?].*)?)$`)

// wantReading returns a URL that pgx reads as sq should read text if it changes it. It's
// the same as text, except for the two kinds of URL that clarifyURL describes. It returns
// false if sq should return an error instead. It's written in another way than clarifyURL,
// and asks pgx what's valid.
func wantReading(text string) (string, bool) {
	if m := paramsURL.FindStringSubmatch(text); m != nil && isHostList(m[1]+m[2]) {
		before := strings.Split(m[3], "&")
		segment, _, _ := strings.Cut(m[4], "@")
		before = append(before, segment)
		params := slices.DeleteFunc(strings.Split(m[3]+m[4], "&"), func(s string) bool { return s == "" })

		valid := strings.Contains(segment, "=") && !slices.ContainsFunc(params, isInvalidParam)
		switch {
		case valid && slices.ContainsFunc(params, isListedParam):
			_, err := url.Parse(m[1] + m[2])
			isControl := func(r rune) bool { return r < ' ' || r == 0x7f }
			return m[1] + m[2] + "/?" + strings.Join(params, "&"),
				err == nil && !strings.Contains(m[2], "#") && !strings.ContainsFunc(text, isControl)
		case slices.ContainsFunc(before, isListedParam):
			return "", false
		}
	}
	if m := rawAtURL.FindStringSubmatch(text); m != nil {
		return strings.ReplaceAll(m[1], "@", "%40") + m[2], true
	}
	return text, true
}

// isHostList returns true if text, a URL with only hosts, is valid. That's so if it has an
// encoded comma, although pgx splits only some of those, and then counts the ports.
func isHostList(text string) bool {
	_, err := pgconn.ParseConfig(text)
	return err == nil || strings.Contains(err.Error(), "port numbers to")
}

func isListedParam(param string) bool {
	name, _, ok := strings.Cut(param, "=")
	name, err := url.PathUnescape(strings.Trim(name, " "))
	return ok && err == nil && (name == "options" || name == strings.ToLower(name) &&
		location.ClassifyParam(drivertype.Pg, name) != location.ParamUnlisted)
}

// isInvalidParam returns true if pgx rejects param because of its form, such as a space or
// "%" that isn't encoded. It doesn't check if the value is valid for that param.
func isInvalidParam(param string) bool {
	name, value, _ := strings.Cut(param, "=")
	return strings.Count(param, "=") != 1 || slices.ContainsFunc([]string{name, value}, func(s string) bool {
		_, err := pgconn.ParseConfig("postgres://h/d?application_name=" + s)
		return err != nil
	})
}

// security has the settings that say how pgx checks the server and logs in to it, for each
// host. They aren't in pgconn.Config.RuntimeParams.
type security struct {
	tls                                                    []tlsSettings
	sslNegotiation, sslCertMode, channelBinding            string
	requireAuth, minProtocol, maxProtocol, krbSrvName, spn string
	validateConnect                                        uintptr // from target_session_attrs
}

type tlsSettings struct {
	enabled, skipVerify, verifiesPeer, verifiesConn bool
	serverName, rootCAs                             string
	minVersion                                      uint16
	clientCert                                      bool
	nextProtos                                      string
}

func securityOf(cfg *pgconn.Config) security {
	sec := security{
		sslNegotiation:  cfg.SSLNegotiation,
		sslCertMode:     cfg.SSLCertMode,
		channelBinding:  cfg.ChannelBinding,
		requireAuth:     cfg.RequireAuth,
		minProtocol:     cfg.MinProtocolVersion,
		maxProtocol:     cfg.MaxProtocolVersion,
		krbSrvName:      cfg.KerberosSrvName,
		spn:             cfg.KerberosSpn,
		validateConnect: reflect.ValueOf(cfg.ValidateConnect).Pointer(),
	}
	// pgx loads a client certificate when it connects, so it isn't in tls.Config.
	clientCerts := reflect.ValueOf(cfg).Elem().FieldByName("clientCertificateLoaders")
	configs := []*tls.Config{cfg.TLSConfig}
	for _, fallback := range cfg.Fallbacks {
		configs = append(configs, fallback.TLSConfig)
	}
	for _, c := range configs {
		if c == nil {
			sec.tls = append(sec.tls, tlsSettings{})
			continue
		}
		var rootCAs string
		if c.RootCAs != nil {
			rootCAs = fmt.Sprintf("%q", c.RootCAs.Subjects()) //nolint:staticcheck // It's only for comparison.
		}
		sec.tls = append(sec.tls, tlsSettings{
			enabled:      true,
			skipVerify:   c.InsecureSkipVerify,
			verifiesPeer: c.VerifyPeerCertificate != nil,
			verifiesConn: c.VerifyConnection != nil,
			serverName:   c.ServerName,
			rootCAs:      rootCAs,
			minVersion:   c.MinVersion,
			clientCert:   clientCerts.MapIndex(reflect.ValueOf(c)).IsValid(),
			nextProtos:   strings.Join(c.NextProtos, ","),
		})
	}
	return sec
}

type hostPort struct {
	host string
	port uint16
}

func hostsOf(cfg *pgconn.Config) []hostPort {
	hosts := []hostPort{{cfg.Host, cfg.Port}}
	for _, fallback := range cfg.Fallbacks {
		hosts = append(hosts, hostPort{fallback.Host, fallback.Port})
	}
	return hosts
}

// isHost returns true if h can be a host. One with an "@" can't, unless it's a socket.
func isHost(h hostPort) bool {
	network, _ := pgconn.NetworkAddress(h.host, h.port)
	return network == "unix" || !strings.Contains(h.host, "@")
}

// FuzzOverride_Secrets checks that no part of a password is in text that quotes a URL that
// sq has changed, as a tool such as pg_dump can, or what pgx reads from it. Only the secrets
// of the original URL are scrubbed.
func FuzzOverride_Secrets(f *testing.F) {
	templates := []string{
		"postgres://alice:PW@db.example/sakila",
		"postgres://alice:PW@db.example/sakila?sslmode=disable&application_name=a",
		"postgres://alice:12?PW@db.example/sakila?sslmode=disable&application_name=a",
		"postgres://alice:12?x=PW@db.example/sakila",
		"postgres://alice:12?user=PW@db.example/sakila",
		"postgres://alice:?PW@h1.example:1,h2.example:2/sakila?application_name=a&connect_timeout=3",
		"postgres://PW@db.example/sakila",
		"postgres://db.example?user=alice&password=PW",
		"postgres://db.example:5432?user=alice&password=PW&connect_timeout=3",
		"postgres://db.example:5432?user=alice&sslpassword=PW",
		"postgres://alice/PW@db.example/sakila",
	}
	for i := range templates {
		for _, pw := range []string{
			"hunter2", "hun1/ter2", "hun1@ter2", "hun1?x=ter2", "hun1?ter2", "hun1#ter2", "hun1%40ter2", `hun1\ter2`,
			"12?hunter2", "12?x=hunter2", "12?user=hunter2", "?hunter2", "hun1&ter2=x", "hun1&&ter2", "hun1=ter2",
		} {
			f.Add(uint8(i), pw)
		}
	}
	loccorpus.Setup(f)

	f.Fuzz(func(t *testing.T, i uint8, pw string) {
		if len(pw) > 100 {
			return
		}
		text := strings.ReplaceAll(templates[int(i)%len(templates)], "PW", pw)
		loc := location.ParseLiteral(drivertype.Pg, text)
		scrubber := &secret.Scrubber{}
		loc.RegisterSecrets(scrubber, nil)

		for _, catalog := range []string{"", "new"} {
			cfg, err := parsePoolConfig(&source.Source{
				Location: loc,
				Catalog:  catalog,
				Options:  options.Options{driver.OptConnOpenTimeout.Key(): 7 * time.Second},
			}, true)
			if err != nil {
				continue
			}

			c := cfg.ConnConfig
			values := []string{cfg.ConnString(), c.User, c.Password, c.Database}
			for _, h := range hostsOf(&c.Config) {
				values = append(values, h.host)
			}
			for name, value := range c.RuntimeParams {
				values = append(values, name, value)
			}
			for _, value := range values {
				// Without the masks, whose "x" can be next to the start of a word.
				got := strings.ReplaceAll(scrubber.Scrub("a "+value+" b, \""+value+"\""), "xxxxx", " ")
				for _, word := range secretWords(pw) {
					if !strings.Contains(loc.Display(), word) {
						require.False(t, secret.HasWord(got, word), "%q is in %q, from %q", word, got, text)
					}
				}
			}
		}
	})
}

// secretWords returns the words of pw that are scrubbed anywhere: each has a letter
// and a digit. One that starts with the end of an escape is left out.
func secretWords(pw string) []string {
	words := strings.FieldsFunc(pw, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return slices.DeleteFunc(words, func(word string) bool {
		return len(word) < 4 || strings.Contains(pw, "%"+word) ||
			!strings.ContainsFunc(word, unicode.IsLetter) || !strings.ContainsFunc(word, unicode.IsDigit)
	})
}
