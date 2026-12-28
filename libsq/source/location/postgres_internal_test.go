package location

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func parsePostgresTemplate(t *testing.T, text string) parsed {
	t.Helper()
	p, ok := locData{typ: drivertype.Pg, text: text}.parse()
	require.True(t, ok, text)
	return p
}

func TestParsePostgres(t *testing.T) {
	for _, tc := range []struct {
		text string
		want []string
	}{
		{
			"postgres://alice:pw@h1:5432,h2/sakila?sslmode=disable",
			[]string{
				"user=alice", "password=pw", "host=h1", "port=5432", "host=h2", "database=sakila",
				"sslmode=disable",
			},
		},
		{
			"postgres://u:a?b#c@h/d#e",
			[]string{"user=u", "password=a?b#c", "host=h", "database=d#e"},
		},
		{
			"postgres://h:5432?user=a@b",
			[]string{"user=h", "password=5432?user=a", "host=b"},
		},
		{
			"postgres://alice@[::1]:5432/d",
			[]string{"user=alice", "host=::1", "port=5432", "database=d"},
		},
		{
			"postgres://h/d?dbname=x&pass%77ord=y",
			[]string{"host=h", "database=d", "database=x", "password=y"},
		},
		{
			"postgres://alice:${env:PW}@h/d?${env:PARAMS}&sslmode=${env:M}",
			[]string{
				"user=alice", "password=${env:PW}", "host=h", "database=d", "sslmode=${env:M}",
			},
		},
		{
			"postgres://alice@h/d?application_name=%2${env:HEX}",
			[]string{"user=alice", "host=h", "database=d", "application_name=%2${env:HEX}"},
		},
		{
			`host=h password='a b\'c' ${env:MORE} dbname = d`,
			[]string{"host=h", `password='a b\'c'`, "database=d"},
		},
		{"password= user=alice", []string{"password=user=alice"}},
		{"dbname='a'password=b", []string{"database='a'", "password=b"}},
		{"${env:BASE}/db", nil},
		{"${env:DSN}", nil},
		{"${env:A} host=h", nil},

		// A part can be empty.
		{"postgres://:@:/?", []string{"user=", "password=", "host=", "port=", "database="}},
		{"postgres://h1,,h2:?a=&", []string{"host=h1", "host=", "host=h2", "port=", "a="}},
		{"postgres://", []string{"host="}},
		{"password=", []string{"password="}},
		{"user='' host=h", []string{"user=''", "host=h"}},
		{"", nil},
		{" \t", nil},

		// A delimiter in a placeholder isn't one.
		{
			"postgres://${file:/a:b@c}:${env:P}@${op://v/h}:${env:N}/${file:/a?b}?a=${x:&=}",
			[]string{
				"user=${file:/a:b@c}", "password=${env:P}", "host=${op://v/h}", "port=${env:N}",
				"database=${file:/a?b}", "a=${x:&=}",
			},
		},
		{"host=${x:a b} user=${x:'}", []string{"host=${x:a b}", "user=${x:'}"}},

		// Outer spaces are part of the text, but not of the value.
		{"postgres://h: 5432 / d ", []string{"host=h", "port= 5432 ", "database= d "}},
		{"postgres:// h1:1,h2:2 ?port= 3 ", []string{"host= h1", "port=1", "host=h2", "port=2 ", "port= 3 "}},

		// The case of a param's name matters to pgx.
		{"postgres://h?Password=x", []string{"host=h", "Password=x"}},
		{"Password=x DBNAME=d", []string{"Password=x", "DBNAME=d"}},

		// Only ASCII whitespace separates keywords, and a backslash can escape it.
		{"host=h\t\n\r\v\fuser=a\u00a0b", []string{"host=h", "user=a\u00a0b"}},
		{`user=a\ b host=c\`, []string{`user=a\ b`, `host=c\`}},
		{`user=\'a b=c`, []string{`user=\'a`, "b=c"}},
		{"host=db;user=alice;password=pw", []string{"host=db;user=alice;password=pw"}},

		// Text that isn't ASCII, or isn't valid UTF-8.
		{
			"postgres://pé:\xff\xfe@h\xc3/é\xff?a=日\xe6&b=\x80",
			[]string{
				"user=pé", "password=\xff\xfe", "host=h\xc3", "database=é\xff", "a=日\xe6", "b=\x80",
			},
		},
		{"user=\xff\xfe password='é\xc3' dbname=\x80", []string{"user=\xff\xfe", "password='é\xc3'", "database=\x80"}},
	} {
		p := parsePostgresTemplate(t, tc.text)
		require.Nil(t, p.err, "%q", tc.text)
		require.False(t, p.hide, "%q", tc.text)
		require.Equal(t, tc.want, partStrings(p, tc.text), "%q", tc.text)
	}
}

// TestParsePostgres_Spans checks the fields of the result other than the parts'
// text.
func TestParsePostgres_Spans(t *testing.T) {
	const pgURL = "postgres://alice:pw@[::1]:5432,h2/d?a=1&${env:X}&dbn%61me=é&b="
	p := parsePostgresTemplate(t, pgURL)
	require.True(t, p.userinfo)
	require.Equal(t, "alice:pw@[::1]:5432,h2", pgURL[p.authority.start:p.authority.end])
	require.Equal(t, []string{"a=1", "dbn%61me=é", "b="}, wholeStrings(p, pgURL))

	// The first "@" is after a "/", so there's no userinfo.
	const noUser = "postgres://h?a=/&b=c@d"
	p = parsePostgresTemplate(t, noUser)
	require.False(t, p.userinfo)
	require.Equal(t, "h", noUser[p.authority.start:p.authority.end])

	const keywords = ` host = h password='a b'${env:X} dbname= 'd'user=''`
	p = parsePostgresTemplate(t, keywords)
	require.False(t, p.userinfo)
	require.Zero(t, p.authority)
	require.Equal(t, []string{"host = h", "password='a b'", "dbname= 'd'", "user=''"}, wholeStrings(p, keywords))
	var quoted []bool
	for _, pt := range p.parts {
		quoted = append(quoted, pt.quoted)
	}
	require.Equal(t, []bool{false, true, true, true}, quoted)
}

// wholeStrings returns the whole text of each param or field of p.
func wholeStrings(p parsed, text string) []string {
	var got []string
	for _, pt := range p.parts {
		if pt.kind == partParam {
			got = append(got, text[pt.whole.start:pt.whole.end])
		}
	}
	return got
}

// TestParsePostgres_Hide checks which locations parse, but have a host or port
// that can be part of the password.
func TestParsePostgres_Hide(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"postgres://u:a@b@old:1/d?host=h", true},
		{"postgres://alice:x/d?port=5432", true},
		{"postgres://alice:x/d?port=", true},
		{"postgres://u:p@a@b,c/d", true},
		{"postgres://u:p@c,a%40b/d", true},
		{"postgres://u:p@a@b%2Cc/d", true},
		{"postgres://h/d?host=a@b,c", true},
		{"postgres://h/d?host=a@b%2Cc", true},
		{"postgres://alice:p@%2Fab@localhost/d", true},
		{"postgres://alice:p@h,%2Fab@h2/d", true},
		{"postgres://alice:p@C%3A%5Cab@localhost/d", true},
		{"postgres://alice:p@%2Fab@old/d?host=h", true},

		{"postgres://u:p@h:1/d?host=h&port=2", false},
		{"postgres://alice:p@%2Fvar%2Fa%40b/d", false},
		{"postgres://u:p@C%3A%5Ctmp%40sock/d", false},
		{"postgres://h/d?host=/var/a@b", false},
		{`postgres://h/d?host=C:\a@b`, false},
		{"postgres://h/d?host=a%40b", false},
		{"postgres://h/d?port=x&port=1", false},
		{"postgres://h/d?user=a@b", false},
		{"host=a@b", false},
	} {
		p := parsePostgresTemplate(t, tc.text)
		require.Nil(t, p.err, tc.text)
		require.Equal(t, tc.want, p.hide, tc.text)
	}
}

func TestDecodePostgres(t *testing.T) {
	for _, tc := range []struct {
		shape string
		want  string
	}{
		{"", ""},
		{"   ", ""},
		{"  a%20b  ", "a b"},
		{"%41%e9%C3", "A\xe9\xc3"},
		{"a+b", "a+b"},
		{"é\xff", "é\xff"},
		{"a\x00\x00b", "a\x00\x00b"},
		// The placeholder supplies the digits.
		{"a%\x00\x00b", "a\x00\x00b"},
		{"a%2\x00\x00b", "a\x00\x00b"},
	} {
		got, err := decodePostgres("@"+tc.shape+"%", span{1, 1 + len(tc.shape)})
		require.Nil(t, err, "%q", tc.shape)
		require.Equal(t, tc.want, got, "%q", tc.shape)
	}

	for _, tc := range []struct {
		shape      string
		wantOffset int
	}{
		{"a b", 1},
		{"  a  b", 3},
		{"\x00 b", 1},
		{"a%", 1},
		{"a%4", 1},
		{"a%4g", 1},
		{"a%g\x00", 1},
		{"a%+1", 1},
		{"a%00", 1},
		{" a%41%zz b", 5},
	} {
		// The text after the span isn't read, although it'd complete an escape.
		_, err := decodePostgres("@"+tc.shape+"41", span{1, 1 + len(tc.shape)})
		require.NotNil(t, err, "%q", tc.shape)
		require.Equal(t, 1+tc.wantOffset, err.offset, "%q", tc.shape)
	}
}
