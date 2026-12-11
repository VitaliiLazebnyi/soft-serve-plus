package ssrf

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/soft-serve/git"
)

var (
	// ErrUnsupportedRemoteScheme is returned when a git remote uses a scheme
	// that is neither a supported network transport nor safe to hand to the
	// git subprocess (e.g. file://, ext::, or a bare local path).
	ErrUnsupportedRemoteScheme = errors.New("remote scheme is not allowed")
	// ErrAmbiguousHost is returned when a remote host is neither a canonical
	// IP literal nor a valid DNS name. Non-canonical IPv4 literals such as
	// "0177.0.0.1" land here: Go reads them as one address and libcurl reads
	// them as another, so they can never be validated safely.
	ErrAmbiguousHost = errors.New("remote host is not a canonical IP or DNS name")
)

// An http transfer slower than GitLowSpeedLimit bytes a second for
// GitLowSpeedTime seconds is aborted. The window is generous because a
// server may send nothing but keepalives while it builds the pack of a large
// repository.
const (
	GitLowSpeedLimit = 1000
	GitLowSpeedTime  = 300
)

// GitRemoteTransport describes how a validated remote will be reached.
type GitRemoteTransport int

const (
	// GitTransportHTTP is an http/https remote. These are validated and
	// pinned to the resolved IP.
	GitTransportHTTP GitRemoteTransport = iota
	// GitTransportGit is a git:// remote. These are validated and pinned to
	// the resolved IP by rewriting the remote URL (url.<addr>.insteadOf).
	GitTransportGit
	// GitTransportSSH is an ssh remote. Reachability is governed by the
	// operator's SSH client key, so these are not IP-validated.
	GitTransportSSH
)

// GitConfigEntry is a single git configuration key/value pair.
type GitConfigEntry = git.ConfigEntry

// ValidatedGitRemote is the result of validating a git remote URL.
type ValidatedGitRemote struct {
	// Transport is the transport the remote will use.
	Transport GitRemoteTransport
	// Config holds per-remote git configuration required for the validation
	// to hold, such as pinning a hostname to the address that was validated.
	// Render it with GitEnv, which also applies the settings that are needed
	// regardless of remote.
	Config []GitConfigEntry
}

// GitEnv renders the environment that must be passed to any git subprocess
// touching the given validated remotes.
//
// Validation alone is not sufficient for a subprocess: git resolves hostnames
// again itself, and follows the first HTTP redirect by default. Both walk
// straight through a validate-then-exec check, so this environment disables
// redirects, turns off any proxy, and pins each validated address. Callers
// MUST apply it to every git command that touches the remote, after the
// server's own environment so that it wins, or the validation means nothing.
//
// It replaces any GIT_CONFIG_* in the server's environment, and so also
// carries git.ServerConfig, which keeps a fetch's automatic maintenance in
// the foreground.
//
// It also aborts an http transfer that stalls (see GitLowSpeedLimit), so a
// remote that stops sending cannot hold the git process open forever.
//
// The environment needs git 2.37 or newer: GIT_CONFIG_COUNT arrived in 2.31
// and http.curloptResolve, which carries the pin, in 2.37. Older git ignores
// what it does not know without an error, so it would fetch unpinned. Callers
// must refuse to run git below that version rather than rely on this.
func GitEnv(remotes ...ValidatedGitRemote) []string {
	entries := []GitConfigEntry{
		// git follows the first HTTP redirect by default, which lets a public
		// URL hand off to an internal one after validation has already
		// passed. This costs imports of moved repositories, which is the
		// right trade for a user-supplied remote.
		{Key: "http.followRedirects", Value: "false"},
		{Key: "http.lowSpeedLimit", Value: strconv.Itoa(GitLowSpeedLimit)},
		{Key: "http.lowSpeedTime", Value: strconv.Itoa(GitLowSpeedTime)},
		// A proxy resolves the remote's hostname itself (curl sends CONNECT
		// host:443), so the pin below never applies, and a proxy usually
		// reaches the very internal networks validation keeps out. An empty
		// http.proxy makes git set CURLOPT_PROXY to "", which overrides
		// http.proxy from any gitconfig and the http_proxy, https_proxy and
		// all_proxy variables curl would otherwise read. A proxy set for one
		// URL or one named remote outranks this key; each validated remote
		// carries the overrides for those (see urlProxyOverride and Named).
		// The server's own Go clients (webhooks, LFS) never use a proxy
		// either.
		{Key: "http.proxy", Value: ""},
		// A remote can advertise a bundle or a packfile URI, which git then
		// fetches itself on clone and fetch, with no validation and no pin.
		// transfer.bundleURI turns off the bundle lookup, and an empty
		// fetch.uriProtocols allows no protocol for packfile URIs, so
		// neither can reach a host that validation never saw. These win over
		// any gitconfig the operator set.
		{Key: "transfer.bundleURI", Value: "false"},
		{Key: "fetch.uriProtocols", Value: ""},
	}
	for _, r := range remotes {
		entries = append(entries, r.Config...)
	}
	// This environment replaces the GIT_CONFIG_* of the server's own, so it
	// carries the settings the server applies to every git process.
	entries = append(entries, git.ServerConfig()...)

	env := git.ConfigEnv(entries...)
	// git:// remotes go through GIT_PROXY_COMMAND or core.gitProxy when one
	// is set, which likewise resolves and connects on its own. An empty
	// GIT_PROXY_COMMAND disables both, since git reads core.gitProxy only
	// when the variable is unset.
	return append(env, "GIT_PROXY_COMMAND=")
}

// ValidateGitRemote validates a git remote URL against private, internal, and
// loopback address ranges, and ssh remotes against the operator's policy.
//
// The result must be passed to GitEnv, and that environment applied to every
// git subprocess touching the remote. Validation on its own does not survive
// contact with git, which re-resolves hostnames and follows redirects.
//
// SSH remotes are not IP-validated: they authenticate with the operator's own
// client key, so which hosts they may reach is a policy question, answered by
// the GitRemotePolicy, not an address-range one.
//
// The hostname lookups it makes are bounded by ctx, so a caller that must not
// stall on a slow resolver can set a deadline.
func ValidateGitRemote(ctx context.Context, remote string, policy GitRemotePolicy) (ValidatedGitRemote, error) {
	if remote == "" {
		return ValidatedGitRemote{}, ErrInvalidURL
	}

	// scp-like syntax is recognized on git's own terms, never as "whatever
	// url.Parse rejects", since Go and libcurl disagree about what parses.
	if user, hasUser, host, ok := parseBareSSHRemote(remote); ok {
		// The bracketed form [user@host:port]:path carries a port. git
		// hands an empty one ("[git@host:]:path") to ssh as part of the
		// host, so it is refused.
		host, port, hasPort := splitHostPort(host)
		if hasPort && port == "" {
			return ValidatedGitRemote{}, fmt.Errorf("%w: empty port", ErrInvalidURL)
		}
		if err := validateSSHHost(user, hasUser, host); err != nil {
			return ValidatedGitRemote{}, err
		}
		if err := policy.checkSSH(ctx, host, port); err != nil {
			return ValidatedGitRemote{}, err
		}
		return ValidatedGitRemote{Transport: GitTransportSSH}, nil
	}

	// The parse error is dropped on purpose: these messages go back to the
	// user, and only the typed error is needed to act on them.
	u, err := url.Parse(remote)
	if err != nil {
		return ValidatedGitRemote{}, fmt.Errorf("%w: cannot parse remote", ErrInvalidURL)
	}

	switch u.Scheme {
	case "ssh", "git+ssh", "ssh+git", "git", "http", "https":
		// url.Parse lowercases the scheme, but git matches it as written:
		// "SSH://host/x" is no ssh remote to git, which looks for a
		// git-remote-SSH helper instead. Only the form git and Go agree
		// on is accepted.
		if !strings.HasPrefix(remote, u.Scheme+"://") {
			return ValidatedGitRemote{}, fmt.Errorf("%w: the scheme must be lower case and followed by \"://\"", ErrInvalidURL)
		}
		if err := checkAuthority(remote, u); err != nil {
			return ValidatedGitRemote{}, err
		}
	}

	switch u.Scheme {
	case "ssh", "git+ssh", "ssh+git":
		// git hands "user:password@host" to ssh as the destination, so a
		// password would reach ssh, and %r, along with the user. ssh has
		// no use for one in the URL.
		if _, ok := u.User.Password(); ok {
			return ValidatedGitRemote{}, fmt.Errorf("%w: an ssh remote cannot carry a password", ErrInvalidURL)
		}
		if err := validateSSHHost(u.User.Username(), u.User != nil, u.Hostname()); err != nil {
			return ValidatedGitRemote{}, err
		}
		if err := policy.checkSSH(ctx, u.Hostname(), u.Port()); err != nil {
			return ValidatedGitRemote{}, err
		}
		return ValidatedGitRemote{Transport: GitTransportSSH}, nil

	case "git":
		// git:// is a plain TCP connect to an arbitrary host:port, so it is
		// as much an SSRF primitive as http and gets the same validation,
		// and the same pin.
		addr, err := validateRemoteHost(ctx, u.Hostname(), policy.lookup)
		if err != nil {
			return ValidatedGitRemote{}, err
		}
		pin, err := gitProtocolPin(remote, u, addr)
		if err != nil {
			return ValidatedGitRemote{}, err
		}
		return ValidatedGitRemote{Transport: GitTransportGit, Config: pin}, nil

	case "http", "https":
		addr, err := validateRemoteHost(ctx, u.Hostname(), policy.lookup)
		if err != nil {
			return ValidatedGitRemote{}, err
		}
		return validatedHTTPRemote(u, addr), nil

	default:
		// file://, ext::, and bare local paths land here. None are network
		// remotes, and ext:: is arbitrary command execution.
		return ValidatedGitRemote{}, fmt.Errorf("%w: %q", ErrUnsupportedRemoteScheme, u.Scheme)
	}
}

// checkAuthority refuses a URL remote whose user and host part git reads
// differently from url.Parse. Go ends that part at the first '/', '?' or
// '#'; git ends it at the first '/' only, percent-decodes it, and hands it to
// ssh as the destination or dials it. So "ssh://git@ok.example?@evil.example/x"
// was checked as ok.example but reaches ssh as "git@ok.example?@evil.example",
// which ssh splits at the last '@'. Rather than list the characters where the
// two parsers part, the part git uses must equal the one that was checked,
// so any difference fails closed.
func checkAuthority(remote string, u *url.URL) error {
	_, rest, ok := strings.Cut(remote, "://")
	if !ok {
		return fmt.Errorf("%w: cannot parse remote", ErrInvalidURL)
	}
	authority, _, _ := strings.Cut(rest, "/")
	decoded, err := url.PathUnescape(authority)
	if err != nil {
		return fmt.Errorf("%w: cannot parse remote", ErrInvalidURL)
	}
	checked := u.Host
	if u.User != nil {
		userinfo := u.User.Username()
		if password, ok := u.User.Password(); ok {
			userinfo += ":" + password
		}
		checked = userinfo + "@" + checked
	}
	if decoded != checked {
		return fmt.Errorf("%w: the host part must end at the first '/' and hold no '?' or '#'", ErrInvalidURL)
	}
	return nil
}

// validateRemoteHost checks a remote host against private and internal ranges,
// returning the validated address so callers can pin it. ctx bounds the
// lookup; lookup resolves hostnames, nil meaning the package resolver
// (net.DefaultResolver outside tests).
func validateRemoteHost(ctx context.Context, host string, lookup lookupFunc) (netip.Addr, error) {
	if host == "" {
		return netip.Addr{}, fmt.Errorf("%w: missing hostname", ErrInvalidURL)
	}

	if isLocalhost(host) {
		return netip.Addr{}, ErrPrivateIP
	}

	// netip.ParseAddr accepts only canonical forms, so non-canonical IPv4
	// literals (octal, hex, short-form) fall through to the DNS name check
	// below and are rejected there rather than being resolved.
	if addr, err := netip.ParseAddr(host); err == nil {
		if isPrivateOrInternal(net.IP(addr.AsSlice())) {
			return netip.Addr{}, ErrPrivateIP
		}
		// A zone is free text that git and libcurl hand on; see isIPLiteral.
		if addr.Zone() != "" {
			return netip.Addr{}, fmt.Errorf("%w: %q", ErrAmbiguousHost, host)
		}
		return addr, nil
	}

	// A trailing dot names the same host, but the pin is written with the
	// host as given ("name.:443:addr"), and libcurl before 7.82 is believed
	// to drop the dot from the request's host before looking the pin up, so
	// the entry would never match and git would resolve the name itself. No
	// real remote is written that way, so it is refused.
	if !isDNSName(host) || strings.HasSuffix(host, ".") {
		return netip.Addr{}, fmt.Errorf("%w: %q", ErrAmbiguousHost, host)
	}

	// The resolver error names the server's DNS resolver ("lookup x on
	// 10.0.0.53:53"), which the importing user has no business learning.
	// Telling "cannot resolve" apart from "private address" is kept on
	// purpose: it is one bit of recon over an authenticated session, and it
	// is what lets a user notice a typo in the hostname.
	ips, err := lookup.resolve(ctx, host)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("%w: cannot resolve hostname", ErrInvalidURL)
	}
	if len(ips) == 0 {
		return netip.Addr{}, fmt.Errorf("%w: no addresses for hostname", ErrInvalidURL)
	}

	// Every resolved address must be public. A hostname answering with both
	// a public and a private address is a rebinding attempt, not a remote.
	for _, ip := range ips {
		if isPrivateOrInternal(ip.IP) {
			return netip.Addr{}, ErrPrivateIP
		}
	}

	// Every answer was checked above, so pinning any one of them is safe.
	// Only the first is pinned: libcurl accepts a list in CURLOPT_RESOLVE
	// only from 7.59, and an older one drops an entry it cannot parse, which
	// would leave git to resolve the name itself. Losing failover between
	// records is the better trade than risking an unpinned fetch.
	addr, ok := netip.AddrFromSlice(ips[0].IP)
	if !ok {
		return netip.Addr{}, fmt.Errorf("%w: unusable address for hostname", ErrInvalidURL)
	}
	return addr.Unmap(), nil
}

// isDNSName reports whether a host is a valid DNS name. The final label must
// not be all-numeric (RFC 1123 section 2.1), which is what separates a real
// hostname from an IPv4 literal that netip rejected as non-canonical.
func isDNSName(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > 253 {
		return false
	}

	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range label {
			c := label[i]
			isAlnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
			if !isAlnum && c != '-' && c != '_' {
				return false
			}
		}
	}

	// An all-numeric final label means this was meant as an IP address. Since
	// netip already rejected it as non-canonical, refuse rather than guess.
	last := labels[len(labels)-1]
	if _, err := strconv.ParseUint(last, 0, 64); err == nil {
		return false
	}

	return true
}

// validatedHTTPRemote returns an http/https remote whose host was validated
// as addr. The address is pinned so git's own resolution cannot return a
// different (private) one, and any proxy configured for the URL is cleared
// (see GitEnv).
func validatedHTTPRemote(u *url.URL, addr netip.Addr) ValidatedGitRemote {
	return ValidatedGitRemote{
		Transport: GitTransportHTTP,
		Config:    append(curlResolvePin(u, addr), urlProxyOverride(u)),
	}
}

// curlResolvePin returns git configuration pinning the URL's host to the
// validated address, or nothing if the URL needs no pinning.
func curlResolvePin(u *url.URL, addr netip.Addr) []GitConfigEntry {
	// An IP literal is already pinned by construction.
	if !addr.IsValid() || isIPLiteral(u.Hostname()) {
		return nil
	}

	port := u.Port()
	if port == "" {
		port = defaultHTTPPort(u.Scheme)
	}

	return []GitConfigEntry{{
		Key:   "http.curloptResolve",
		Value: fmt.Sprintf("%s:%s:%s", u.Hostname(), port, addr.String()),
	}}
}

// gitProtocolPin returns git configuration pinning a git:// remote's host to
// the validated address, or nothing if the remote needs no pinning. git dials
// git:// itself rather than through libcurl, so there is no resolve option;
// instead url.<pinned>.insteadOf rewrites the remote, as written, to the
// same remote with the address in place of the host, and git connects to
// that literal without resolving anything. The request then carries
// host=<address> instead of the name, which only matters to a server that
// tells virtual hosts apart.
//
// remote is the text git is given, u its parse. The prefix replaced is taken
// from remote, up to and including the slash that ends the host, so it
// matches however git reads the host part. A remote with user info or no
// path is refused rather than left unpinned: git:// has no use for either,
// and either could make the prefix miss.
func gitProtocolPin(remote string, u *url.URL, addr netip.Addr) ([]GitConfigEntry, error) {
	const scheme = "git://"
	errShape := fmt.Errorf("%w: a git:// remote must be git://host[:port]/path", ErrInvalidURL)
	if u.User != nil || !strings.HasPrefix(u.Path, "/") || !strings.HasPrefix(remote, scheme) {
		return nil, errShape
	}
	authority, _, ok := strings.Cut(remote[len(scheme):], "/")
	if !ok {
		return nil, errShape
	}
	// An IP literal is already pinned by construction.
	if !addr.IsValid() || isIPLiteral(u.Hostname()) {
		return nil, nil
	}
	host := addr.String()
	if addr.Is6() {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" {
		host += ":" + port
	}
	return []GitConfigEntry{{
		Key:   "url." + scheme + host + "/.insteadOf",
		Value: scheme + authority + "/",
	}}, nil
}

// urlProxyOverride returns git configuration clearing any proxy configured
// for the URL itself. git picks among http.<url>.* keys by how specifically
// they match, not by order, so the plain empty http.proxy GitEnv sets loses
// to an operator's [http "https://*.example.com"] proxy. The remote's own
// URL is the most specific match there is, and the later of two equally
// specific keys wins, which is GIT_CONFIG_* over any configuration file.
//
// The user name stays in the key, since a key naming the user outranks one
// that does not; the password is dropped, since git ignores it for matching
// and it has no business in the environment.
func urlProxyOverride(u *url.URL) GitConfigEntry {
	key := *u
	if key.User != nil {
		key.User = url.User(key.User.Username())
	}
	return GitConfigEntry{Key: "http." + key.String() + ".proxy", Value: ""}
}

// Named returns the remote with configuration clearing remote.<name>.proxy,
// which git reads for an http remote it knows by name (a clone's "origin",
// or each remote a mirror sync fetches) and which overrides every http.proxy
// key. Callers that run git against a named remote must use it.
func (v ValidatedGitRemote) Named(name string) ValidatedGitRemote {
	if v.Transport != GitTransportHTTP || name == "" {
		return v
	}
	v.Config = append(slices.Clip(v.Config), GitConfigEntry{Key: "remote." + name + ".proxy", Value: ""})
	return v
}

// cloneRemoteName is the name ForClone has git clone give the remote.
const cloneRemoteName = "origin"

// ForClone returns the remote ready for git clone, which knows it by the
// name in clone.defaultRemoteName: that name is fixed to "origin" so that
// the remote.origin.proxy Named clears is the one clone reads.
func (v ValidatedGitRemote) ForClone() ValidatedGitRemote {
	if v.Transport != GitTransportHTTP {
		return v
	}
	v = v.Named(cloneRemoteName)
	v.Config = append(v.Config, GitConfigEntry{Key: "clone.defaultRemoteName", Value: cloneRemoteName})
	return v
}

// isIPLiteral reports whether a host is already a canonical IP address. An
// IPv6 address with a zone is not: netip accepts any text after the '%'.
func isIPLiteral(host string) bool {
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Zone() == ""
}

// parseBareSSHRemote recognizes git's scp-like remote syntax
// (user@host:path, [user@host:port]:path, user@[v6:addr]:path) and returns
// the user, whether there was an '@' for one (hasUser), and the host. The
// rules mirror git's connect.c: "://" is a URL, a slash before the first
// colon is a local path, "::" selects a remote helper, and brackets count
// only at the start or right after "user@". A DOS drive prefix ("C:/repo",
// "C:repo") is a local path as git for Windows reads it
// (has_dos_drive_prefix); it is refused on every OS rather than allowed as
// the ssh host "C" where git would open a local repository instead.
func parseBareSSHRemote(remote string) (user string, hasUser bool, host string, ok bool) {
	userHost, ok := bareSSHUserHost(remote)
	if !ok {
		return "", false, "", false
	}
	if at := strings.LastIndexByte(userHost, '@'); at >= 0 {
		return userHost[:at], true, userHost[at+1:], true
	}
	return "", false, userHost, true
}

// bareSSHUserHost returns the "user@host" part of an scp-like remote, with
// any brackets removed, or false if remote is not one.
func bareSSHUserHost(remote string) (string, bool) {
	colon, slash := strings.IndexByte(remote, ':'), strings.IndexByte(remote, '/')
	if strings.Contains(remote, "://") || colon < 0 || (slash >= 0 && slash < colon) || hasDOSDrivePrefix(remote) {
		return "", false
	}
	userHost, rest := remote[:colon], remote[colon:]
	if open := strings.IndexByte(remote, '['); open == 0 || (open > 0 && open < colon && remote[open-1] == '@') {
		end := strings.IndexByte(remote, ']')
		if end < 0 {
			return "", false
		}
		userHost, rest = remote[:open]+remote[open+1:end], remote[end+1:]
	}
	if !strings.HasPrefix(rest, ":") || strings.HasPrefix(rest, "::") {
		return "", false
	}
	return userHost, true
}

// hasDOSDrivePrefix reports whether s starts with a drive letter and a
// colon, as git's has_dos_drive_prefix does on Windows.
func hasDOSDrivePrefix(s string) bool {
	return len(s) >= 2 && s[1] == ':' && ('a' <= s[0] && s[0] <= 'z' || 'A' <= s[0] && s[0] <= 'Z')
}

// validateSSHHost rejects SSH remotes with no host, whose user or host would
// reach ssh as a command-line option, whose user is not a plain name, or
// whose host is not a plain DNS name or IP literal without a zone. The host
// rule is what lets an allowlist match mean anything: ssh connects to exactly
// the name that was matched.
//
// The user and host reach ssh as -l and the destination, and from there an
// ssh config's ProxyCommand or Match exec may expand them (%r, %h) into a
// shell command; OpenSSH before 9.6 does not check them (CVE-2023-51385). So
// the user is limited to the characters of an account name, and the host to
// a DNS name or an address; a zone ("fe80::1%anything") is free text.
//
// hasUser says whether the remote had an '@' for a user: git then hands
// "user@host" to ssh, so an empty user would reach it as "@host".
func validateSSHHost(user string, hasUser bool, host string) error {
	if host == "" {
		return fmt.Errorf("%w: missing hostname", ErrInvalidURL)
	}
	if strings.HasPrefix(host, "-") || strings.HasPrefix(user, "-") {
		return fmt.Errorf("%w: ssh user or host looks like a command-line option", ErrInvalidURL)
	}
	if hasUser && user == "" {
		return fmt.Errorf("%w: empty ssh user", ErrInvalidURL)
	}
	if user != "" && !isSSHUser(user) {
		return fmt.Errorf("%w: ssh user may only hold letters, digits, '.', '_' and '-'", ErrInvalidURL)
	}
	if !isDNSName(host) && !isIPLiteral(host) {
		return fmt.Errorf("%w: %q", ErrAmbiguousHost, host)
	}
	return nil
}

// sshUserChars are the characters an ssh user may hold.
const sshUserChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-"

// isSSHUser reports whether user matches [A-Za-z0-9._-]+.
func isSSHUser(user string) bool {
	return user != "" && strings.Trim(user, sshUserChars) == ""
}
