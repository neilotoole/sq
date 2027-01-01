package secret_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/secret"
)

func TestScrubber(t *testing.T) {
	testCases := []struct {
		values   []string
		in, want string
	}{
		// Eight or more characters: masked anywhere.
		{[]string{"hunter2pass"}, "xhunter2passx", "xxxxxxx"},
		// Shorter: only as a whole word.
		{[]string{"hunter2"}, "user hunter2, hunter22", "user xxxxx, hunter22"},
		{[]string{"a"}, "database a is a bad name", "database xxxxx is xxxxx bad name"},
		{[]string{"$ecr3t!"}, `"$ecr3t!" x$ecr3t!x`, `"xxxxx" xxxxxxx`},
		{[]string{"pw"}, "my_pw_x", "my_xxxxx_x"},
		{[]string{"été"}, "été étés", "xxxxx étés"},
		// After an escape, a short value is a whole word.
		{[]string{"abc1"}, `x%3Dabc1 \nabc1 \u200aabc1`, `x%3Dxxxxx \nxxxxx \u200axxxxx`},
		// Encoded and quoted forms.
		{[]string{"p@ss w#rd"}, "p%40ss+w%23rd p%40ss%20w%23rd p@ss%20w%23rd", "xxxxx xxxxx xxxxx"},
		{[]string{"a/b:c"}, "a%2Fb%3Ac a%2fb%3ac", "xxxxx xxxxx"},
		// As in the key of an S3 object.
		{[]string{"a/b+c d=e"}, "a/b%2Bc%20d%3De a%2Fb%2Bc%20d%3De", "xxxxx xxxxx"},
		// The path of a URL, where a "/" isn't escaped.
		{[]string{"/t0k en9/é"}, "http://h/t0k%20en9/%C3%A9?q /t0k%20en9/%c3%a9", "http://hxxxxx?q xxxxx"},
		{[]string{"tab\there\"q"}, `"tab\there\"q"`, `"xxxxx"`},
		// Non-ASCII characters quoted as ASCII.
		{[]string{"pässwörd1"}, `"p\u00e4ssw\u00f6rd1"`, `"xxxxx"`},
		// Control characters, as JSON and as %q quote them.
		{[]string{"pass\x01word"}, `pass\u0001word`, "xxxxx"},
		{[]string{"pässwörd\x01"}, `pässwörd\x01`, "xxxxx"},
		// JSON, with and without HTML escaping.
		{[]string{"ab<c>&defg"}, `ab\u003cc\u003e\u0026defg`, "xxxxx"},
		{[]string{"pass<\x01>word"}, `pass<\u0001>word`, "xxxxx"},
		// Characters are counted, not bytes: six of them make a short value.
		{[]string{"pässwö"}, "xpässwöx", "xpässwöx"},
		// Matches that touch.
		{[]string{"abcdefgh", "ijklmnop"}, "abcdefghijklmnop", "xxxxx"},
		// Matches that overlap.
		{[]string{"hunter2", "hunter2pass"}, "hunter2pass", "xxxxx"},
		{[]string{"abcdefgh", "efghijkl"}, "abcdefghijkl", "xxxxx"},
		// Nothing to mask, and text that isn't valid UTF-8.
		{[]string{"", "  "}, "a  b", "a  b"},
		{[]string{"hunter2"}, "", ""},
		{[]string{"hunter2"}, "\xff\xfehunter2\xff", "\xff\xfexxxxx\xff"},
	}
	for _, tc := range testCases {
		s := &secret.Scrubber{}
		s.Add(tc.values...)
		got := s.Scrub(tc.in)
		require.Equal(t, tc.want, got, "%q", tc.values)
		require.Equal(t, got, s.Scrub(got), "scrubbing twice changes nothing")
	}

	var none *secret.Scrubber
	none.Add("x")
	require.Equal(t, "x", none.Scrub("x"))
}

func TestScrubber_AddExcept(t *testing.T) {
	s := &secret.Scrubber{}
	s.AddExcept([]string{"alice", "sakila"}, "sakila", "hunter2")
	require.Equal(t, "alice sakila xxxxx", s.Scrub("alice sakila hunter2"))
}

func TestScrubber_Concurrent(t *testing.T) {
	s := &secret.Scrubber{}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			password := fmt.Sprintf("password-%02d", i)
			s.Add(password)
			// assert, because require can't be used off the test goroutine.
			assert.Equal(t, "is xxxxx", s.Scrub("is "+password))
		})
	}
	wg.Wait()
}

func TestHasWord(t *testing.T) {
	testCases := []struct {
		text, v string
		want    bool
	}{
		{"app_sales/x", "sales", true},
		{"a%3Dsales", "sales", true},
		{"salesman", "sales", false},
		{"salesman sales", "sales", true},
		{"alice@[::1]:1/d", "[::1]:1", true},
		{"[::1]:12", "[::1]:1", false},
		{"sales", "", false},
		{"", "", false},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, secret.HasWord(tc.text, tc.v), "%q in %q", tc.v, tc.text)
	}
}

func BenchmarkScrub(b *testing.B) {
	const line = "failed to open the source: connection refused by the server; "
	short := strings.Repeat(line, 5)[:300]
	long := strings.Repeat(line, 100_000/len(line)+1)[:100_000]

	for _, bc := range []struct {
		name   string
		values int
		text   string
	}{
		{"values=0/bytes=300", 0, short},
		{"values=10/bytes=300", 10, short},
		{"values=200/bytes=300", 200, short},
		{"values=10/bytes=100KB", 10, long},
	} {
		b.Run(bc.name, func(b *testing.B) {
			s := &secret.Scrubber{}
			for i := range bc.values {
				s.Add(fmt.Sprintf("p@ss w#rd-%03d", i))
			}
			b.SetBytes(int64(len(bc.text)))
			b.ReportAllocs()
			for b.Loop() {
				_ = s.Scrub(bc.text)
			}
		})
	}
}
