// SPDX-License-Identifier: GPL-2.0-or-later

package agent

import (
	"path"
	"regexp"
	"strings"
)

// commandRisk finds risky actions by reading the command line (see readShell) and looking at which
// programs it runs with which arguments, so options in front of the action (`git -C dir push`,
// `kubectl -n prod delete`), a full path (`/bin/rm`) or a wrapper (`env`, `xargs`, `sh -c`) do not
// hide it. It works together with the patterns in approval.go: either one is enough to ask.
//
// It is a guard rail against mistakes and careless commands, not a boundary: a program the agent
// wrote can do the same things without naming them. The sandbox, the egress rules and the scope of the
// credentials are the boundary.
func (p *ApprovalPolicy) commandRisk(src string, depth int) string {
	return (&riskScan{p: p, downloads: map[string]bool{}}).script(src, depth)
}

type riskScan struct {
	p         *ApprovalPolicy
	downloads map[string]bool // files fetched earlier in the same command line
}

const maxShellDepth = 6

var (
	assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)
	reserved   = map[string]bool{"if": true, "then": true, "else": true, "elif": true, "do": true, "while": true, "until": true, "!": true, "{": true, "}": true, "fi": true, "done": true}
	shells     = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ash": true, "ksh": true, "fish": true}
	// interpreters run a program given on standard input
	interpreters = map[string]bool{"python": true, "python3": true, "perl": true, "ruby": true, "node": true, "php": true}
	// wrappers run the command that follows them; the value lists their options that take a value
	wrappers = map[string]string{"env": "-u --unset -C --chdir", "command": "", "builtin": "", "exec": "-a", "nohup": "", "setsid": "", "time": "-f -o", "busybox": "",
		"stdbuf": "-i -o -e", "nice": "-n", "ionice": "-c -n -p", "timeout": "-k -s --kill-after --signal", "xargs": "-I -n -P -L -d -a -E -s --max-args --max-procs --arg-file --delimiter --replace", "watch": "-n", "flock": "-w"}
)

func (s *riskScan) script(src string, depth int) string {
	if depth > maxShellDepth {
		return "runs commands nested too deeply to check"
	}
	cmds, ok := readShell(src)
	if !ok {
		return "the command could not be read (an unclosed quote or bracket)"
	}
	for i, c := range cmds {
		for _, w := range c.words {
			for _, sub := range w.subs {
				if why := s.script(sub, depth+1); why != "" {
					return why
				}
			}
		}
		var from *shCommand
		if c.piped && i > 0 {
			from = &cmds[i-1]
		}
		if why := s.command(c, c.words, from, depth); why != "" {
			return why
		}
	}
	return ""
}

// command checks one simple command; words is what is left of it after any wrapper.
func (s *riskScan) command(c shCommand, words []shWord, from *shCommand, depth int) string {
	for len(words) > 0 && (reserved[words[0].text] || assignment.MatchString(words[0].text)) {
		words = words[1:]
	}
	if len(words) == 0 {
		return ""
	}
	name := strings.ToLower(path.Base(words[0].text))
	if strings.Contains(name, "$") {
		return "the program to run is only known when the command runs"
	}
	args := words[1:]
	switch {
	case name == "sudo" || name == "doas" || name == "su" || name == "pkexec":
		return "attempts to elevate privileges"
	case name == "command" && len(args) > 0 && strings.HasPrefix(args[0].text, "-") && strings.ContainsAny(args[0].text, "vV"):
		return "" // asks where a program is; runs nothing
	case shells[name]:
		return s.shell(c, args, from, depth)
	case name == "eval":
		var parts []string
		for _, a := range args {
			if a.dynamic {
				return "runs a command that is only known when it runs"
			}
			parts = append(parts, a.text)
		}
		return s.script(strings.Join(parts, " "), depth+1)
	case name == "source" || name == ".":
		if len(args) > 0 {
			return s.runsFile(args[0])
		}
		return ""
	}
	if s.downloads[cleanFile(words[0].text)] {
		return "runs a file it has just downloaded"
	}
	if opts, ok := wrappers[name]; ok {
		return s.wrapped(c, name, strings.Fields(opts), args, from, depth)
	}
	if interpreters[name] || strings.HasPrefix(name, "python3.") {
		if len(args) > 0 && !strings.HasPrefix(args[0].text, "-") {
			return s.runsFile(args[0])
		}
		if (len(args) == 0 || args[0].text == "-") && fetches(from) {
			return "pipes a download into an interpreter"
		}
		return ""
	}
	if name == "find" {
		return s.find(c, args, depth)
	}
	if name == "curl" || name == "wget" {
		s.noteDownload(name, c, args)
	}
	t := make([]string, len(args))
	for i, a := range args {
		t[i] = a.text
	}
	switch name {
	case "rm":
		return rmRisk(t, false)
	case "git":
		return s.git(args, depth)
	}
	return toolRisk(name, t)
}

func (s *riskScan) shell(c shCommand, args []shWord, from *shCommand, depth int) string {
	for i, a := range args {
		if !strings.HasPrefix(a.text, "-") || a.text == "-" {
			if a.text == "" && a.dynamic || a.text == "-" {
				break // what follows `<` is not the script
			}
			return s.runsFile(a)
		}
		if !strings.HasPrefix(a.text, "--") && strings.Contains(a.text, "c") { // -c, -lc, -ec
			for _, script := range args[i+1:] {
				if strings.HasPrefix(script.text, "-") {
					continue
				}
				if t := strings.TrimSpace(script.text); script.dynamic && strings.HasPrefix(t, "$") {
					return "runs a command that is only known when it runs"
				}
				return s.script(script.text, depth+1)
			}
			return ""
		}
	}
	for _, a := range args {
		if len(a.subs) > 0 {
			return "runs what another command prints"
		}
	}
	if c.hasStdin {
		return s.script(c.stdin, depth+1)
	}
	if from != nil {
		return "pipes text into a shell"
	}
	return ""
}

// runsFile checks the script file a shell or interpreter is given.
func (s *riskScan) runsFile(w shWord) string {
	if len(w.subs) > 0 {
		return "runs what another command prints"
	}
	if s.downloads[cleanFile(w.text)] {
		return "runs a file it has just downloaded"
	}
	return ""
}

func (s *riskScan) wrapped(c shCommand, name string, withValue []string, args []shWord, from *shCommand, depth int) string {
	i := 0
	for i < len(args) {
		t := args[i].text
		if name == "env" && assignment.MatchString(t) {
			i++
			continue
		}
		if name == "env" && (t == "-S" || t == "--split-string") && i+1 < len(args) {
			return s.script(args[i+1].text, depth+1)
		}
		if !strings.HasPrefix(t, "-") || t == "-" {
			break
		}
		i++
		if t == "--" {
			break
		}
		for _, v := range withValue {
			if t == v {
				i++
			}
		}
	}
	if (name == "timeout" || name == "flock") && i < len(args) {
		i++ // the duration, or the lock file
	}
	if i >= len(args) {
		return ""
	}
	rest := args[i:]
	if name == "xargs" {
		if path.Base(rest[0].text) == "rm" {
			t := make([]string, 0, len(rest))
			for _, a := range rest[1:] {
				t = append(t, a.text)
			}
			return rmRisk(t, true)
		}
		from = nil // the command does not read the pipe itself
	}
	return s.command(c, rest, from, depth)
}

func (s *riskScan) find(c shCommand, args []shWord, depth int) string {
	filtered, outside, started := false, false, false
	for i, a := range args {
		t := a.text
		if strings.HasPrefix(t, "-") {
			started = true
		}
		if !started && (strings.HasPrefix(t, "/") && !strings.HasPrefix(t, wsPrefix+"/") && t != wsPrefix || strings.HasPrefix(t, "~") || strings.Contains(t, "..") || a.dynamic) {
			outside = true
		}
		switch t {
		case "-name", "-iname", "-path", "-ipath", "-regex", "-iregex", "-newer", "-mtime", "-mmin", "-size", "-empty":
			filtered = true
		case "-delete":
			if outside || !filtered {
				return "deletes everything it finds"
			}
		case "-exec", "-execdir", "-ok", "-okdir":
			end := len(args)
			for j := i + 1; j < len(args); j++ {
				if args[j].text == ";" || args[j].text == "+" {
					end = j
					break
				}
			}
			run := args[i+1 : end]
			if len(run) > 0 && path.Base(run[0].text) == "rm" {
				var r []string
				for _, x := range run[1:] {
					r = append(r, x.text)
				}
				if recursiveRm(r) && (outside || !filtered) || outside {
					return "deletes everything it finds"
				}
				continue
			}
			if why := s.command(c, run, nil, depth+1); why != "" {
				return why
			}
		}
	}
	return ""
}

func fetches(c *shCommand) bool {
	if c == nil {
		return false
	}
	for _, w := range c.words {
		if b := path.Base(w.text); b == "curl" || b == "wget" {
			return true
		}
	}
	return false
}

func cleanFile(f string) string { return strings.TrimPrefix(path.Clean(f), wsPrefix+"/") }

func (s *riskScan) noteDownload(name string, c shCommand, args []shWord) {
	add := func(f string) {
		if f != "" && f != "-" {
			s.downloads[cleanFile(f)] = true
		}
	}
	for _, f := range c.writes {
		if f != "/dev/null" {
			add(f)
		}
	}
	named := false
	for i, a := range args {
		t := a.text
		next := ""
		if i+1 < len(args) {
			next = args[i+1].text
		}
		switch {
		case name == "curl" && (t == "--output" || !strings.HasPrefix(t, "--") && strings.HasPrefix(t, "-") && strings.HasSuffix(t, "o")), name == "wget" && (t == "--output-document" || t == "-O" || strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && strings.HasSuffix(t, "O")):
			add(next)
			named = true
		case strings.HasPrefix(t, "--output=") || strings.HasPrefix(t, "--output-document="):
			_, f, _ := strings.Cut(t, "=")
			add(f)
			named = true
		}
	}
	remote := name == "wget"
	for _, a := range args {
		remote = remote || a.text == "--remote-name" || strings.HasPrefix(a.text, "-") && !strings.HasPrefix(a.text, "--") && strings.Contains(a.text, "O")
	}
	if remote && !named {
		for _, a := range args {
			if u := a.text; strings.Contains(u, "://") {
				u, _, _ = strings.Cut(u, "?")
				add(path.Base(u))
			}
		}
	}
}

// ---- git ----

var gitValueOptions = map[string]bool{"-C": true, "--git-dir": true, "--work-tree": true, "--namespace": true, "--config-env": true, "--exec-path": true, "--attr-source": true}

func (s *riskScan) git(args []shWord, depth int) string {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i].text, "-") {
		t := args[i].text
		if t == "-c" && i+1 < len(args) {
			if strings.HasPrefix(strings.ToLower(args[i+1].text), "alias.") {
				return "runs a git command under another name"
			}
			i++
		} else if gitValueOptions[t] {
			i++
		}
		i++
	}
	if i >= len(args) {
		return ""
	}
	sub, rest := args[i], args[i+1:]
	if sub.dynamic {
		return "the git command is only known when it runs"
	}
	has := func(long string, short byte) bool {
		for _, a := range rest {
			if a.text == "--" {
				return false
			}
			if long != "" && (a.text == long || strings.HasPrefix(a.text, long+"=")) {
				return true
			}
			if short != 0 && len(a.text) > 1 && a.text[0] == '-' && a.text[1] != '-' && strings.IndexByte(a.text[1:], short) >= 0 {
				return true
			}
		}
		return false
	}
	first := ""
	if len(rest) > 0 {
		first = rest[0].text
	}
	switch sub.text {
	case "push":
		return s.push(rest, has)
	case "reset":
		if has("--hard", 0) {
			return "discards uncommitted work"
		}
	case "clean":
		if has("--force", 'f') {
			return "deletes untracked files"
		}
	case "branch":
		if has("", 'D') || has("--delete", 'd') && has("--force", 'f') {
			return "force-deletes a branch"
		}
	case "checkout", "restore", "switch":
		if has("--force", 'f') || has("--discard-changes", 0) {
			return "discards uncommitted work"
		}
		if sub.text != "switch" && !has("--staged", 'S') {
			for _, a := range rest {
				if a.text == "." || a.text == "./" || a.text == ":/" || a.text == "*" {
					return "discards uncommitted work"
				}
			}
		}
	case "stash":
		if first == "drop" || first == "clear" {
			return "deletes stashed work"
		}
	case "update-ref":
		if has("", 'd') {
			return "deletes a branch or tag"
		}
	case "filter-branch", "filter-repo":
		return "rewrites the repository's history"
	case "submodule":
		for j, a := range rest {
			if a.text == "foreach" {
				var parts []string
				for _, w := range rest[j+1:] {
					if !strings.HasPrefix(w.text, "--") {
						parts = append(parts, w.text)
					}
				}
				return s.script(strings.Join(parts, " "), depth+1)
			}
		}
	}
	return ""
}

func (s *riskScan) push(rest []shWord, has func(string, byte) bool) string {
	for _, a := range rest {
		if strings.HasPrefix(a.text, "--force") { // --force, --force-with-lease, --force-if-includes
			return "force push rewrites remote history"
		}
	}
	switch {
	case has("", 'f'):
		return "force push rewrites remote history"
	case has("--mirror", 0) || has("--prune", 0):
		return "overwrites or deletes remote branches"
	case has("--delete", 'd'):
		return "deletes a remote branch"
	case has("--all", 0) || has("--branches", 0):
		return "pushes every branch"
	}
	var pos []shWord
	for i := 0; i < len(rest); i++ {
		switch t := rest[i].text; {
		case t == "-o" || t == "--push-option" || t == "--repo" || t == "--receive-pack" || t == "--exec":
			i++
		case strings.HasPrefix(t, "-"):
		default:
			pos = append(pos, rest[i])
		}
	}
	const unknown = "pushes whichever branch is checked out; name the branch to push"
	if len(pos) < 2 {
		return unknown
	}
	for _, r := range pos[1:] {
		ref := r.text
		if strings.HasPrefix(ref, "+") {
			return "force push rewrites remote history"
		}
		src, dst, both := strings.Cut(ref, ":")
		if !both {
			dst = src
		} else if src == "" {
			return "deletes a remote ref"
		}
		dst = strings.TrimPrefix(strings.TrimPrefix(dst, "refs/"), "heads/")
		if dst == "HEAD" || dst == "@" || dst == "" || strings.Contains(dst, "$") || strings.Contains(dst, "*") {
			return unknown
		}
		if s.p.protected[dst] {
			return "pushes straight to " + dst + ", the branch others build on"
		}
	}
	return ""
}

// ---- rm ----

func recursiveRm(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--recursive" || strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsAny(a, "rR") {
			return true
		}
	}
	return false
}

// rmRisk checks a recursive rm. unknownTargets means the names come from another command.
func rmRisk(args []string, unknownTargets bool) string {
	if !recursiveRm(args) {
		return ""
	}
	if unknownTargets {
		return "recursive delete of whatever another command lists"
	}
	options := true
	for _, t := range args {
		if options && strings.HasPrefix(t, "-") {
			options = t != "--"
			continue
		}
		if t == "" {
			continue
		}
		clean := path.Clean(t)
		switch {
		case strings.ContainsAny(t, "$`") || strings.HasPrefix(t, "~"):
			return "recursive delete with an unresolvable or home path"
		case clean == wsPrefix || t == wsPrefix+"/*":
			return "recursive delete of the whole workspace"
		case strings.HasPrefix(t, "/") && !strings.HasPrefix(clean, wsPrefix+"/"):
			return "recursive delete outside the workspace"
		case strings.Contains(t, ".."):
			return "recursive delete using a parent-directory path"
		case t == "*" || t == ".*" || t == "./*" || clean == ".":
			return "recursive delete of everything in the current directory"
		}
	}
	return ""
}

// ---- other tools ----

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// toolVerbs are the words that make a tool's command risky wherever they stand among its arguments, so
// options and their values in front of them do not matter.
var toolVerbs = map[string]struct {
	verbs  map[string]bool
	reason string
}{
	"kubectl":   {set("delete apply replace scale drain cordon uncordon rollout patch edit create run expose set taint autoscale"), "changes a Kubernetes cluster"},
	"oc":        {set("delete apply replace scale drain cordon uncordon rollout patch edit create run expose set taint new-app"), "changes a Kubernetes cluster"},
	"helm":      {set("install upgrade uninstall delete rollback push"), "changes a Kubernetes cluster"},
	"terraform": {set("apply destroy import taint untaint"), "changes real infrastructure"},
	"tofu":      {set("apply destroy import taint untaint"), "changes real infrastructure"},
	"pulumi":    {set("up update destroy"), "changes real infrastructure"},
	"wrangler":  {set("deploy publish delete rollback put"), "deploys or deletes on Cloudflare"},
	"cf":        {set("deploy publish delete rollback put"), "deploys or deletes on Cloudflare"},
	"fly":       {set("deploy launch destroy scale"), "deploys or deletes on Fly.io"},
	"flyctl":    {set("deploy launch destroy scale"), "deploys or deletes on Fly.io"},
	"npm":       {set("publish unpublish deprecate"), "publishes a package"},
	"pnpm":      {set("publish unpublish"), "publishes a package"},
	"yarn":      {set("publish"), "publishes a package"},
	"bun":       {set("publish"), "publishes a package"},
	"cargo":     {set("publish yank"), "publishes a package"},
	"uv":        {set("publish"), "publishes a package"},
	"poetry":    {set("publish"), "publishes a package"},
	"twine":     {set("upload"), "publishes a package"},
	"gem":       {set("push yank"), "publishes a package"},
}

// toolPairs are risky two-word commands: the second word after the first, options allowed between.
var toolPairs = map[string][]struct{ a, b, reason string }{
	"terraform": {{"state", "rm mv push", "changes real infrastructure"}},
	"tofu":      {{"state", "rm mv push", "changes real infrastructure"}},
	"gh": {
		{"repo", "delete create edit archive rename", "changes GitHub resources"}, {"release", "create delete edit upload", "changes GitHub resources"},
		{"secret", "set delete remove", "changes GitHub resources"}, {"variable", "set delete", "changes GitHub resources"}, {"workflow", "run enable disable", "changes GitHub resources"},
		{"pr", "create merge close reopen", "opens or changes a pull request"},
	},
	"glab": {{"mr", "create merge close reopen", "opens or changes a pull request"}, {"repo", "create delete archive", "changes GitLab resources"}, {"release", "create delete", "changes GitLab resources"}},
	"tea":  {{"pulls", "create merge close", "opens or changes a pull request"}, {"pull", "create merge close", "opens or changes a pull request"}, {"pr", "create merge close", "opens or changes a pull request"}},
	"docker": {
		{"system", "prune", "deletes Docker resources"}, {"volume", "rm prune", "deletes Docker resources"}, {"image", "rm prune", "deletes Docker resources"}, {"container", "rm prune", "deletes Docker resources"},
	},
}

func toolRisk(name string, args []string) string {
	var words []string
	for _, a := range args {
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
		}
	}
	if t, ok := toolVerbs[name]; ok {
		for _, w := range words {
			if t.verbs[w] {
				return t.reason
			}
		}
	}
	for _, p := range toolPairs[name] {
		for i, w := range words {
			if w != p.a {
				continue
			}
			for _, next := range words[i+1:] {
				if set(p.b)[next] {
					return p.reason
				}
			}
		}
	}
	has := func(opts ...string) bool {
		for _, a := range args {
			for _, o := range opts {
				if a == o || strings.HasPrefix(a, o+"=") {
					return true
				}
			}
		}
		return false
	}
	switch name {
	case "gh", "glab":
		if len(words) > 0 && words[0] == "api" || len(words) > 1 && words[1] == "api" {
			return apiRisk(args)
		}
	case "docker", "podman", "nerdctl":
		for _, w := range words {
			switch {
			case w == "push":
				return "publishes an image"
			case w == "rm" || w == "rmi":
				return "deletes Docker resources"
			case w == "down" && has("-v", "--volumes"):
				return "deletes Docker volumes"
			}
		}
	case "mvn", "gradle", "gradlew":
		for _, w := range words {
			if w == "deploy" || w == "publish" {
				return "publishes a package"
			}
		}
	}
	return ""
}

// apiRisk checks `gh api` and `glab api`: anything but a read changes something.
func apiRisk(args []string) string {
	const why = "changes something through the service's API"
	method, fields := "", false
	for i, a := range args {
		switch {
		case (a == "-X" || a == "--method") && i+1 < len(args):
			method = args[i+1]
		case strings.HasPrefix(a, "--method="):
			method = strings.TrimPrefix(a, "--method=")
		case strings.HasPrefix(a, "-X") && len(a) > 2:
			method = a[2:]
		case a == "-f" || a == "-F" || strings.HasPrefix(a, "--field") || strings.HasPrefix(a, "--raw-field") || strings.HasPrefix(a, "--input"):
			fields = true // these make it a POST unless a method is given
		}
	}
	if method == "" && fields || method != "" && !strings.EqualFold(method, "GET") && !strings.EqualFold(method, "HEAD") {
		return why
	}
	return ""
}
