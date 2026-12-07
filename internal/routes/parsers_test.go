package routes

import (
	"fmt"
	"testing"
)

func TestGitStatus(t *testing.T) {
	text := "# branch.oid abc\n# branch.head feature/x\n# branch.upstream origin/feature/x\n# branch.ab +2 -5\n" +
		"1 M. N... 100644 100644 100644 a b src/a.ts\n1 .M N... 100644 100644 100644 a b src/b.ts\n" +
		"2 RM N... 100644 100644 100644 a b R100 new.ts\told.ts\nu UU N... 1 2 3 4 a b c conflict.ts\n? notes.txt\n"
	info := ParseStatus(text)
	got := fmt.Sprintf("%v %v %v %v %v %v %v", info["branch"], info["ahead"], info["behind"], info["staged"], info["changed"], info["untracked"], info["conflicts"])
	if got != "feature/x 2 5 2 2 1 1" {
		t.Error(got)
	}
}

func TestRemoteWithoutToken(t *testing.T) {
	if got := SafeRemote("https://user:ghp_secret@github.com/a/b.git"); got != "https://github.com/a/b.git" {
		t.Error(got)
	}
	if got := SafeRemote("git@github.com:a/b.git"); got != "git@github.com:a/b.git" {
		t.Error(got)
	}
}

func rows(listeners []Listener) string {
	text := ""
	for _, l := range listeners {
		pid := "-"
		if l.Pid != nil {
			pid = fmt.Sprint(*l.Pid)
		}
		text += fmt.Sprintf("%d %q %s|", l.Port, l.Process, pid)
	}
	return text
}

func TestSS(t *testing.T) {
	text := "LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:* users:((\"docker-proxy\",pid=1234,fd=4))\n" +
		"LISTEN 0 511 *:8081 *:*\nLISTEN 0 128 [::1]:631 [::]:*\n"
	found := ParseSS(text)
	if got := rows(found); got != `5432 "docker-proxy" 1234|8081 "" -|631 "" -|` {
		t.Error(got)
	}
	if found[2].Address != "::1" {
		t.Error(found[2].Address)
	}
}

func TestLsofAndNetstat(t *testing.T) {
	if got := rows(ParseLsof("p501\ncnode\nn*:3000\nn127.0.0.1:9229\np77\ncpostgres\nn[::1]:5432\n")); got != `3000 "node" 501|9229 "node" 501|5432 "postgres" 77|` {
		t.Error(got)
	}
	netstat := "  TCP    0.0.0.0:135   0.0.0.0:0   LISTENING   1100\n  TCP    [::]:8081   [::]:0   LISTENING   4242\n  TCP  1.2.3.4:5 6.7.8.9:1 ESTABLISHED 1\n"
	found := ParseNetstat(netstat, map[int]string{4242: "node.exe"})
	if len(found) != 2 || found[0].Port != 135 || found[0].Process != "" || found[1].Port != 8081 || found[1].Process != "node.exe" {
		t.Error(rows(found))
	}
}
