# Soft Serve Plus

> [!NOTE]
> This repository uses SHA-256 object IDs. It is a fork of
> [charmbracelet/soft-serve](https://github.com/charmbracelet/soft-serve); the earlier SHA-1
> history, with the GitHub fork link, issues and pull requests, is archived at
> [VitaliiLazebnyi/soft-serve-plus-sha1](https://github.com/VitaliiLazebnyi/soft-serve-plus-sha1).

<p>
    <a href="https://github.com/VitaliiLazebnyi/soft-serve-plus/actions/workflows/build.yml"><img src="https://github.com/VitaliiLazebnyi/soft-serve-plus/actions/workflows/build.yml/badge.svg" alt="Build Status"></a>
</p>

Soft Serve Plus is a maintained fork of [Soft Serve](https://github.com/charmbracelet/soft-serve) by
[Charm](https://charm.sh). Charm has sunset the original project and no longer
ships security updates for it, so fixes and new features land here instead.

The binary is still called `soft`, and configuration, environment variables
(`SOFT_SERVE_*`) and data layout are unchanged, so an existing Soft Serve
installation can switch to Soft Serve Plus in place.

A tasty, self-hostable Git server for the command line. 🍦

- Easy to navigate TUI available over SSH
- Clone repos over SSH, HTTP (smart protocol), or Git protocol
- Git LFS support with both HTTP and SSH backends
- Manage repos with SSH
- Create repos on demand with SSH or `git push`
- Browse repos, files and commits with SSH-accessible UI
- Print files over SSH with or without syntax highlighting and line numbers
- Easy access control
  - SSH authentication using public keys
  - Allow/disallow anonymous access
  - Add collaborators with SSH public keys
  - Repos can be public or private
  - User access tokens

## Where can I see it?

Start a server locally and connect to it over SSH:

```bash
# Start a server, making your SSH key the admin
SOFT_SERVE_INITIAL_ADMIN_KEYS="$(cat ~/.ssh/id_ed25519.pub)" soft serve

# In another terminal: open the TUI
ssh localhost -p 23231

# Print out a directory tree for a repo
ssh localhost -p 23231 repo tree my-repo

# Print a file with syntax highlighting and line numbers
ssh localhost -p 23231 repo blob my-repo README.md -c -l
```

Or you can use Soft Serve Plus to browse local repositories using `soft browse
[directory]`, `soft [directory]`, or running `soft` anywhere within a Git
repository, including a linked worktree.

## Installation

Soft Serve Plus is a single binary called `soft`.

Download a binary, or a `.deb`, `.rpm` or `.apk` package, from the
[releases][releases] page. Binaries are available for Linux, macOS, FreeBSD and
Windows. The Linux packages include a Systemd service.

[releases]: https://github.com/VitaliiLazebnyi/soft-serve-plus/releases

Every file listed in `checksums.txt`, and the image, has a build provenance
attestation; check one with
`gh attestation verify <file> --repo VitaliiLazebnyi/soft-serve-plus` (or
`oci://ghcr.io/vitaliilazebnyi/soft-serve-plus:<tag>` for the image).
Rebuilding a release from its tag gives the same `checksums.txt`, and the
same image manifest digest for each platform as long as Alpine still serves
the same package versions and the build uses the same BuildKit version (a
newer one may lay out or compress layers differently). That was checked for
linux/amd64 and linux/arm64, not linux/arm/v7. The image's index (tag) digest
differs on every build: it lists SBOM and provenance attestations that record
the build time.

A [Docker image][docker] is available as `ghcr.io/vitaliilazebnyi/soft-serve-plus`.

[docker]: https://github.com/VitaliiLazebnyi/soft-serve-plus/blob/main/docker.md

Or build it from source (Go 1.27.5 or later is required):

```bash
git clone https://github.com/VitaliiLazebnyi/soft-serve-plus.git
cd soft-serve-plus
go install ./cmd/soft
```

> [!NOTE]
> Packages named `soft-serve` from Homebrew, Apt/Yum, Winget, Arch, Nix or
> Docker Hub install the original Soft Serve, without the changes in this fork.
> The Soft Serve Plus `.deb`, `.rpm` and `.apk` packages replace the original
> `soft-serve` package; for other installs, remove the original first.

## Setting up a server

Make sure `git` is installed, then run `soft serve`. That’s it.

This will create a `data` directory that will store all the repos, ssh keys,
and database.

By default, program configuration is stored within the `data` directory. But,
this can be overridden by setting a custom path to a config file with `SOFT_SERVE_CONFIG_LOCATION`
that is pre-created. If the file pointed to by `SOFT_SERVE_CONFIG_LOCATION` does
not exist, Soft Serve Plus refuses to start instead of falling back to the default
config. The one exception is `$SOFT_SERVE_DATA_PATH/config.yaml`, the default
location, where a default config is generated on the first start.

To change the default data path use `SOFT_SERVE_DATA_PATH` environment variable.

```sh
SOFT_SERVE_DATA_PATH=/var/lib/soft-serve soft serve
```

At startup the server logs a warning for each `SOFT_SERVE_*` variable it does
not read, such as a misspelt one, as it does for an unknown config file key.

Soft Serve Plus creates the data directory with mode `0700` and the default
`config.yaml` with mode `0600`, so other local users cannot read repositories,
the database or secrets. A directory or config that already exists keeps its
mode; tighten it yourself (`chmod 700 data`) if it is group- or world-readable.
Packages install `/etc/soft-serve.conf` with mode `0600`, and an upgrade
tightens an existing one that still has the old `0644` mode.

When you run Soft Serve Plus for the first time, make sure you have the
`SOFT_SERVE_INITIAL_ADMIN_KEYS` environment variable is set to your ssh
authorized key. Any added key to this variable will be treated as admin with
full privileges.

Using this environment variable, Soft Serve Plus will create a new `admin` user that
has full privileges. You can rename and change the user settings later.

The keys are reconciled every time `soft serve` starts, not only the first
time (`soft admin migrate` does not do this). A key you add to
`initial_admin_keys` later is attached to the admin user that owns the other
configured keys, or, if no admin owns one, to the admin named `admin` (created
if there is no admin at all). If the configured keys belong to several admins,
or there are admins but none is named `admin`, the key is not attached to
anyone and a warning is logged; it is still an admin key through the config.
A key that already belongs to a non-admin user is left on that user, who is
not promoted; a warning is logged.

To rotate a key, replace it in `initial_admin_keys` and restart. A key that
was seeded on the first start or attached on a later one is removed from the
user it was attached to when it leaves the config, even if that user is no
longer an admin. Keys added or removed with the `user` commands stay in the
database when you remove them from the config: remove those with
`user remove-pubkey`. To keep an attached key after dropping it from the
config, run `user remove-pubkey` and then `user add-pubkey` for it first.

A database first started by an older version did not record which keys its
first start seeded, so such a key stays when it leaves the config. On such a
database, each start logs a warning for every key of the `admin` user that is
neither in `initial_admin_keys` nor recorded as attached from it. If it is an
old initial admin key, remove it with `user remove-pubkey admin`; to keep it,
list it in `initial_admin_keys`, which also silences the warning. A database
created by this version does not warn: its seeded keys are recorded, so a key
without a record was added by hand. One imported from Soft Serve v0.6 tables
does, since the keys it imported have no record.

Blank lines and lines starting with `#` are ignored. An entry that is not a
valid key is read as a key file path if it has no spaces in it, and is ignored
otherwise (a warning counts the ignored entries). So a single word, such as
`admin_key`, a bare base64 key blob, or a key pasted without the space after
its type (`ssh-ed25519AAAA...`), is taken for a file name. While an entry names
a key file that cannot be read or holds no key (for example a secret that is
not mounted yet, a stale path, or such a mistyped key with no file of that
name), no key is removed, since the file may hold a key that is still wanted:
removed admin keys stay in place, and an error names the file and every key
kept because of it. Fix or remove the entry to let the removal happen. Every instance that
shares a database must use the same `initial_admin_keys`: a run with a
different list attaches and removes keys to match its own list.

If you'd like a repository to exist the moment the server finishes booting,
with no human logging in to run `repo create`, set `SOFT_SERVE_DEFAULT_REPO`
to a repository name. This is useful for GitOps tools like ArgoCD that need a
git remote to point at as part of their own bootstrap (e.g. from a Helm chart
or Terraform apply):

```sh
SOFT_SERVE_INITIAL_ADMIN_KEYS="$(cat ~/.ssh/id_ed25519.pub)" \
SOFT_SERVE_DEFAULT_REPO=gitops \
  soft serve
```

The repository is created empty, exactly as if a human had run
`repo create gitops` with no flags: public, or private when `default_private`
is set; only its *existence* is guaranteed on
boot, not its reachability, which is still governed entirely by the
`anon-access`/`allow-keyless` settings described below. Booting again against
the same data directory is a no-op if the repository already exists. The
repository is owned by the admin user with the lowest ID; if there is no admin
user, it is not created and a warning is logged.

Check out [Systemd][systemd] on how to run Soft Serve Plus as a service using
Systemd. The `.deb` and `.rpm` packages from the [releases][releases] page come
with a Systemd service unit.

[systemd]: https://github.com/VitaliiLazebnyi/soft-serve-plus/blob/main/systemd.md

### Server Configuration

Once you start the server for the first time, the settings will be in
`config.yaml` under your data directory. The default `config.yaml` is
self-explanatory and will look like this:

A `config.yaml` must hold a single YAML document. The server reads only the
first one, so a setting after a `---` separator would be ignored; such a file
is refused at startup with an error. A bare trailing `---` is allowed.

```yaml
# Soft Serve Plus Server configurations

# The name of the server.
# This is the name that will be displayed in the UI.
name: "Soft Serve Plus"

# Logging configuration.
log:
  # Log format to use. Valid values are "json", "logfmt", and "text".
  format: "text"
  # Time format for the log "time" field.
  # Should be described in Golang's time format.
  time_format: "2006-01-02 15:04:05"
  # Path to the log file. Leave empty to write to stderr. A relative path
  # is relative to the data directory.
  #path: ""

# The SSH server configuration.
ssh:
  # Enable SSH.
  enabled: true

  # The address on which the SSH server will listen.
  listen_addr: ":23231"

  # The public URL of the SSH server.
  # This is the address that will be used to clone repositories.
  public_url: "ssh://localhost:23231"

  # The path to the SSH server's private key, created as an Ed25519 key if
  # missing. It must be an unencrypted Ed25519, RSA or ECDSA key, or
  # `soft serve` refuses to start.
  key_path: "ssh/soft_serve_host_ed25519"

  # The path to the server's client private key. This key will be used to
  # authenticate the server to make git requests to ssh remotes.
  client_key_path: "ssh/soft_serve_client_ed25519"

  # How the server's ssh client verifies host keys of ssh remotes it imports
  # or mirrors from, checked against <data_path>/ssh/known_hosts.
  # "accept-new" records a host key on first contact and refuses a changed
  # one (needs OpenSSH 7.6 or newer). "yes" refuses any host that is not
  # already in known_hosts; use it with a pre-seeded known_hosts file. The
  # client always runs with BatchMode=yes, so it fails fast instead of
  # prompting for a passphrase.
  client_strict_host_key_checking: "accept-new"

  # The ssh hosts that repositories may be imported from or mirrored. The
  # client key above is presented to every host a user imports from, so list
  # only hosts you trust that key with. Entries are hostnames, IP addresses,
  # or CIDR ranges, each with an optional port. When the list is empty, only
  # server admins may import from or mirror ssh remotes. Once the list is
  # non-empty it binds admins too: they may then reach only the hosts it
  # names. A mirror is synced with its owner's privileges, so mirroring
  # from ssh needs an owner with the admin flag or a host on this list.
  # CIDR entries are checked against DNS only at import or sync time and ssh
  # resolves the name again, so prefer hostnames for anything you do not
  # control. The list is matched against the name given to ssh; your
  # ssh_config still applies to it.
  client_allowed_hosts: []
    # - "git.internal.example"
    # - "gitlab.corp:2222"
    # - "10.0.0.0/8"

  # The maximum number of seconds a connection can take, whatever it does.
  # The idle timeout is reset by every packet, keepalives included, so this
  # is what bounds a connection that stays busy or keeps a command running,
  # such as a TUI session left open. The default of 6 hours lets a large
  # clone over a slow link finish. A value of 0 means no timeout.
  max_timeout: 21600

  # The number of seconds a connection can be idle before it is closed.
  # A value of 0 means no timeout.
  idle_timeout: 600

  # The maximum number of SSH connections open at once, in total and from
  # one client address (one IPv4 address or one IPv6 /64). Connections over
  # a limit are closed straight away. A connection holds its place from the
  # moment it is accepted until it authenticates, which a client has 2
  # minutes to do. A value of 0 means no limit.
  # Many clients behind one NAT or CI egress address share the per-address
  # limit; raise max_connections_per_ip, or set it to 0, for such setups.
  max_connections: 256
  max_connections_per_ip: 32

  # The maximum number of git services (clones and fetches, archives and
  # pushes) running for SSH sessions at once, in total and for one client
  # address. A connection may run several sessions, so these bound the git
  # processes the connection limits alone do not. A service over a limit is
  # refused with a message and the client may retry. A value of 0 means no
  # limit.
  # Only those services count. The short commands that read a repository
  # (repo info, tree, blob, commit, branch and tag) and git LFS over SSH do
  # not: they are never refused by these limits, and are bounded by the
  # connection limits and the fixed limit of 10 sessions per connection
  # instead.
  # A quarter of each limit is kept for accounts and server admins: sessions
  # that need no registered key, such as a clone of a public repository, may
  # fill the rest and no more. Sessions from loopback only count towards the
  # total, so a proxy on the same host does not share one address's limit;
  # clients behind a proxy or NAT on another address do, so raise
  # max_git_processes_per_ip for them, or set it to 0.
  max_git_processes: 64
  max_git_processes_per_ip: 16

  # The number of seconds a git service over SSH may go without the client
  # sending, or the service writing, a byte before it is ended and gives its
  # place under max_git_processes back. SSH keepalives do not count, so a
  # client cannot hold a place by opening a service and sending nothing. A
  # value of 0 means no timeout.
  git_idle_timeout: 300

  # The signature algorithms the SSH server accepts for client public key
  # authentication. When empty, the server accepts every algorithm
  # golang.org/x/crypto/ssh considers secure, which leaves out the SHA-1 based
  # ssh-rsa signature. (The key exchanges, ciphers and MACs are always the ones
  # x/crypto considers secure, without hmac-sha1.) RSA keys still work through
  # rsa-sha2-256 and rsa-sha2-512, which OpenSSH 7.2 and later use. DSA keys
  # (ssh-dss) are not supported. Names x/crypto does not implement are
  # rejected at startup. A list replaces the default, so to let an old client
  # that only signs with ssh-rsa authenticate, copy the default list and
  # append it. Builds with Go 1.27 or later also accept ssh-mldsa-44,
  # ssh-mldsa-65, ssh-mldsa-87 and the hybrid ssh-mldsa44-ed25519 by default;
  # add those too to keep them:
  #   public_key_auth_algorithms:
  #     - "ssh-ed25519"
  #     - "sk-ssh-ed25519@openssh.com"
  #     - "sk-ecdsa-sha2-nistp256@openssh.com"
  #     - "ecdsa-sha2-nistp256"
  #     - "ecdsa-sha2-nistp384"
  #     - "ecdsa-sha2-nistp521"
  #     - "rsa-sha2-256"
  #     - "rsa-sha2-512"
  #     - "ssh-rsa" # legacy, appended
  public_key_auth_algorithms: []

# The Git daemon configuration.
git:
  # Enable the Git daemon.
  enabled: true

  # The address on which the Git daemon will listen.
  listen_addr: ":9418"

  # The public URL of the Git daemon server.
  # This is the address that will be used to clone repositories.
  public_url: "git://localhost"

  # The maximum number of seconds a connection can take. The idle timeout
  # is reset by every byte, so this is what bounds a client that trickles
  # its request or reads its pack slowly. The default of 6 hours lets a
  # large clone over a slow link finish; git daemon's --timeout bounds only
  # inactivity, like idle_timeout. A value of 0 means no timeout.
  max_timeout: 21600

  # The number of seconds a connection can be idle before it is closed.
  # A value of 0 means no timeout. The default of 60 seconds lets a client
  # pause between its requests, such as between ls-refs and fetch, without
  # losing the connection.
  # Independently of it, a client has 10 seconds to send its request.
  # While a pack is prepared, keepalives are sent every idle_timeout/2
  # seconds (at least 1) so that the connection does not go idle.
  idle_timeout: 60

  # The maximum number of concurrent connections, in total (at least 1)
  # and from one client address (one IPv4 address or one IPv6 /64; 0 means
  # no limit). Connections beyond either are refused with "too many
  # connections". Loopback clients (127.0.0.0/8, ::1) have no per-address
  # limit. Behind a TCP proxy that connects from a non-loopback address,
  # such as another host or another container, every client has the
  # proxy's address and shares one address's limit: set
  # max_connections_per_ip to 0 there and limit clients at the proxy. Raise
  # it when many clients share one NAT or CI egress address. The
  # per-address limit keeps one address from taking every connection, not
  # a few addresses together.
  max_connections: 32
  max_connections_per_ip: 8

# The HTTP server configuration.
http:
  # Enable the HTTP server.
  enabled: true

  # The address on which the HTTP server will listen.
  listen_addr: ":23232"

  # The path to the TLS private key.
  tls_key_path: ""

  # The path to the TLS certificate. Set both paths to serve HTTPS, or
  # neither to serve plain HTTP.
  tls_cert_path: ""

  # The public URL of the HTTP server.
  # This is the address that will be used to clone repositories.
  # Make sure to use https:// if you are using TLS. The server logs a
  # warning at startup when TLS is set and this is http:// on the listen
  # address.
  public_url: "http://localhost:23232"

  # The maximum number of seconds a request can take. The idle timeout is
  # reset by every byte, so this is what bounds a client that trickles its
  # request or reads the response slowly. The default of 6 hours lets a
  # large clone over a slow link finish; a reverse proxy's timeouts (such as
  # nginx's proxy_read_timeout) usually bound only inactivity, like
  # idle_timeout. A value of 0 means no timeout.
  max_timeout: 21600

  # The number of seconds a request can go without reading from or writing
  # to the client before it is closed. Time the server spends working
  # between reads and writes does not count.
  # A value of 0 means no timeout.
  idle_timeout: 60

  # The maximum number of git, LFS and go get requests served at once, in
  # total and from one client address (one IPv4 address or one IPv6 /64).
  # Requests over a limit get 503 Service Unavailable. A value of 0 means no limit.
  # Loopback clients (127.0.0.0/8, ::1) have no per-address limit, so a
  # reverse proxy on the same host is bound only by max_connections. Behind
  # a reverse proxy that connects from a non-loopback address, such as
  # another host or another container, every client has the proxy's address
  # and shares one address's limit: set max_connections_per_ip to 0 there
  # and limit clients at the proxy. Raise it when many clients share one
  # NAT or CI egress address. The per-address limit keeps one address from
  # taking every request slot, not a few addresses together.
  max_connections: 64
  max_connections_per_ip: 16

  # The cross-origin request security options
  cors:
    # The allowed cross-origin headers
    allowed_headers:
      - "Accept"
      - "Accept-Language"
      - "Content-Language"
      - "Content-Type"
      - "Origin"
      - "X-Requested-With"
      - "User-Agent"
      - "Authorization"
      - "Access-Control-Request-Method"
      - "Access-Control-Allow-Origin"
    # The allowed cross-origin URLs. The public URL is always allowed.
    allowed_origins: []
      # - "https://example.com"
    # The allowed cross-origin methods
    allowed_methods:
      - "GET"
      - "HEAD"
      - "POST"
      - "PUT"
      - "OPTIONS"

# The stats server configuration.
stats:
  # Enable the stats server.
  enabled: true

  # The address on which the stats server will listen. It serves Prometheus
  # metrics at /metrics without authentication, and they name repositories,
  # private ones included, so keep it off untrusted networks.
  listen_addr: "localhost:23233"

# The database configuration.
db:
  # The database driver to use.
  # Valid values are "sqlite" and "postgres".
  driver: "sqlite"
  # The database data source name.
  # This is driver specific and can be a file path or connection string.
  # With SQLite, foreign keys are always enforced (a data source that turns
  # them off is refused), a busy database is waited on for 5 seconds unless
  # the data source sets its own busy_timeout, and the database is in WAL
  # mode unless the data source sets its own journal_mode. On a network file
  # system (NFS, SMB), add "&_pragma=journal_mode(DELETE)" before the first
  # start of a version with WAL as the default: that start switches an
  # existing database to WAL.
  # A relative SQLite path, including the path in a relative "file:" URI, is
  # relative to the data directory. ":memory:" and in-memory "file:" URIs
  # are used as written.
  data_source: "soft-serve.db?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"

  # The maximum number of open database connections. 0 means no limit.
  # With Postgres, set it below the server's max_connections (minus what
  # other clients use) so a burst of requests waits for a free connection
  # instead of failing.
  max_open_conns: 0

# Git LFS configuration.
lfs:
  # Enable Git LFS.
  enabled: true
  # Enable Git LFS over SSH (the git-lfs-transfer protocol).
  ssh_enabled: false
  # The largest LFS object, in bytes, that an upload may have, over HTTP and
  # SSH; a larger one is refused. Objects a repository import (--lfs) or a
  # mirror sync would download are held to it too: one whose pointer declares
  # more is skipped and logged. 0 means no limit. A value over 1 PiB is refused
  # at startup. The default is 5 GiB.
  max_object_size: 5368709120

# Cron job configuration
jobs:
  # How often pull mirrors sync: a standard five-field cron spec or a
  # descriptor such as "@hourly" or "@every 10m". Set to "" to disable
  # mirror syncing. An empty SOFT_SERVE_JOBS_MIRROR_PULL does not disable
  # it; it keeps this value.
  mirror_pull: "@every 10m"

# Repository webhook configuration.
webhook:
  # Private and internal destinations webhooks may be sent to. Webhooks to
  # loopback, private networks and other internal addresses are refused
  # unless listed here. Entries are hostnames, IP addresses, or CIDR ranges,
  # each with an optional port (a URL without a port uses 80 for http and
  # 443 for https). An IP or CIDR entry allows the addresses it covers,
  # whatever hostname the webhook URL names. A hostname entry allows that
  # name to resolve to loopback, RFC1918, CGNAT or IPv6 unique local
  # addresses, and the name is resolved again for every delivery, so list
  # only names whose DNS you trust. Link-local and cloud metadata addresses
  # (such as 169.254.169.254) are reachable only through an IP or CIDR entry
  # inside their own range; a broad range such as 0.0.0.0/0 does not open
  # them. The list is checked when a webhook is created or updated, and
  # again on every delivery, so existing webhooks follow the current list.
  allowed_hosts: []
    # - "jenkins.internal.example"
    # - "10.0.0.0/8"
    # - "127.0.0.1:8080"

# Additional admin keys. A listed key that no account holds is still a
# server admin over SSH, git transport included, but it can't take LFS locks
# or get an HTTP LFS token (git-lfs-authenticate): both need an account.
# An entry may also be the path to a file in authorized_keys format; a
# relative path is relative to the data directory.
#initial_admin_keys:
#  - "ssh-ed25519 AAAAC3NzaC1lZDI1..."

# Override the anon-access and allow-keyless settings (normally managed at
# runtime with the "settings" command and stored in the database). While
# set, these take precedence over the database on every read, not just on
# first run. This is intended for scripted, non-production bootstrapping
# (e.g. a throwaway server for local dev tooling), not for production use.
# "admin-access" with allow_keyless: true gives anyone who can reach the
# server full admin access. Valid anon_access values are "no-access",
# "read-only", "read-write" and "admin-access".
#anon_access: "read-only"
#allow_keyless: true

# Only server admins (admin accounts or initial_admin_keys) may create
# repositories. Registered non-admins and anonymous users cannot create or
# import. Renaming counts as creating the new name, so repository owners and
# admin-access collaborators can no longer rename their repositories.
# Anonymous access to a name that does not exist yet is capped at read-only
# whatever anon_access says. Access to existing repositories is not affected.
# Defaults to false.
#admin_only_create: false

# Maximum number of repositories each user may create (repo create, repo
# import and push-to-create). Server admins are exempt, and repositories
# created without an account all count together as one user. A user at the
# limit is refused; existing repositories are kept. Imports still running
# count against the limit. 0 means no limit.
#max_repos_per_user: 0

# Maximum size, in bytes, of a push, over HTTP and SSH. It is passed to git
# as receive.maxInputSize, and a gzip-compressed HTTP push is bounded by it
# after decompression. A larger push is refused. It also caps the size of a
# repository that "repo import" clones and that a pull mirror fetches into:
# git is stopped once the repository is larger on disk. 0 means no limit. A
# value over 1 PiB is refused at startup. The default is 5 GiB. A gzip-
# compressed fetch request is not a push: it is limited to a fixed 64 MiB
# after decompression, and a larger one fails the fetch.
max_push_size: 5368709120

# Check every object of a push (git's receive.fsckObjects) and refuse a push
# with a malformed one, so such objects are not stored and served to cloners.
# Off by default: repositories with a long history often hold objects that
# fail the checks, and pushing them would then fail.
#fsck_objects: false

# Make repositories created without an explicit visibility private:
# push-to-create over SSH and HTTP, repo create and repo import without
# --private, and default_repo. "repo create --private=false" still creates a
# public repository. An anonymous user could not access a private
# repository (it would be owned by the default admin), so when this is set
# anonymous push-to-create is refused, and anonymous repo create and repo
# import need --private=false. Defaults to false (such repositories are
# public).
#default_private: false

# Hash algorithm of repositories created empty: repo create without
# --object-format, push-to-create and default_repo. "sha1" (the default) or
# "sha256". A push-to-create must come from a repository of this format. An
# imported repository keeps the format of its source, and existing
# repositories are never converted. SHA-1 and SHA-256 repositories are served
# side by side.
#default_object_format: sha1

# Name of a repository to create automatically on boot if it doesn't already
# exist. Empty disables this behavior.
#default_repo: ""
```

Keys the server does not know, such as a misspelt `admin_only_creat`, are
ignored. `soft serve` logs a warning naming each one and its line, so check the
log after editing `config.yaml`.

You can also use environment variables, to override these settings. All server
settings environment variables start with `SOFT_SERVE_` followed by the setting
name all in uppercase. A variable set to the empty string leaves a single
setting as the file set it, but clears a list setting (such as
`SOFT_SERVE_SSH_CLIENT_ALLOWED_HOSTS=`); `SOFT_SERVE_INITIAL_ADMIN_KEYS` is
merged with the file's keys instead. Here are some examples:

- `SOFT_SERVE_NAME`: The name of the server that will appear in the TUI
- `SOFT_SERVE_SSH_LISTEN_ADDR`: SSH listen address
- `SOFT_SERVE_SSH_KEY_PATH`: SSH host key-pair path
- `SOFT_SERVE_HTTP_LISTEN_ADDR`: HTTP listen address
- `SOFT_SERVE_HTTP_PUBLIC_URL`: HTTP public URL used for cloning
- `SOFT_SERVE_GIT_MAX_CONNECTIONS`, `SOFT_SERVE_GIT_MAX_CONNECTIONS_PER_IP`: How many git daemon connections are open at once, in total (default `32`, at least 1) and from one client address (default `8`, one IPv4 address or one IPv6 /64); more are refused with "too many connections". `0` means no per-address limit. Loopback clients (127.0.0.0/8, `::1`) have no per-address limit. Behind a TCP proxy that connects from a non-loopback address, such as another host or another container, every client has the proxy's address and all share 8: set the per-address limit to `0` there and limit clients at the proxy. The per-address limit stops one address from taking every connection; four addresses together still can, at the defaults
- `SOFT_SERVE_SSH_MAX_TIMEOUT`, `SOFT_SERVE_GIT_MAX_TIMEOUT`: Seconds an SSH or git daemon connection may last in all (default `21600`, 6 hours). `0` means no limit
- `SOFT_SERVE_HTTP_MAX_TIMEOUT`, `SOFT_SERVE_HTTP_IDLE_TIMEOUT`: Seconds an HTTP request may take in all (default `21600`, 6 hours) or go without reading the request body or writing the response (default `60`). `0` means no limit
- `SOFT_SERVE_LFS_MAX_OBJECT_SIZE`: The largest LFS object, in bytes, that an upload may have, over HTTP and SSH (default `5368709120`, 5 GiB). An upload batch marks a larger object with a 413 error and an upload of one is refused with 413; over SSH the command fails. An LFS object that a `repo import --lfs` or a mirror sync would download is skipped, with a warning, when its pointer declares more. `0` means no limit. A value over 1 PiB (1125899906842624 bytes) is refused at startup. An older `config.yaml` has no `lfs.max_object_size` key, so the default applies after an upgrade
- `SOFT_SERVE_HTTP_MAX_CONNECTIONS`, `SOFT_SERVE_HTTP_MAX_CONNECTIONS_PER_IP`: How many git, LFS and `go get` requests over HTTP are served at once, in total (default `64`) and from one client address (default `16`); more get 503. `0` means no limit. Loopback clients (127.0.0.0/8, `::1`) have no per-address limit, so a reverse proxy on the same host is bound only by the total. Behind a reverse proxy that connects from a non-loopback address, such as another host or another container, every client has the proxy's address and all share 16: set the per-address limit to `0` there and limit clients at the proxy. The per-address limit stops one address from taking every slot; four addresses together still can, at the defaults
- Upgrading: `config.yaml` is written only on first start, so a server upgraded from a version whose `max_timeout` default was `0` keeps `max_timeout: 0` for SSH, the git daemon and HTTP; the server logs a warning at startup for each enabled server whose `max_timeout` is `0`. An older `config.yaml` has no `http.max_connections_per_ip` or `git.max_connections_per_ip` key, so the defaults of `16` and `8` apply after the upgrade; set them to `0` behind a proxy that connects from a non-loopback address
- Upgrading: the git daemon's `idle_timeout` default is now `60` seconds, but a `config.yaml` written by an earlier version keeps `git.idle_timeout: 3`, which closes an ordinary fetch between its requests or while upload-pack counts objects. The file is never rewritten, so the value stays until you change it: the server logs a warning at startup for any `git.idle_timeout` above `0` and below `60`. To pick up the new default, delete the `idle_timeout` line under `git:` in `config.yaml` or set it to `60`; `SOFT_SERVE_GIT_IDLE_TIMEOUT` overrides the file, so unset it too if it is set
- Upgrading: the git services over SSH (clones, fetches, archives and pushes) are capped by `ssh.max_git_processes` (default `64`) and `ssh.max_git_processes_per_ip` (default `16`, per IPv4 address or IPv6 /64), and one that sends and receives nothing for `ssh.git_idle_timeout` seconds (default `300`; SSH keepalives do not count) is ended. A quarter of each cap is kept for accounts and admins; sessions without a registered key may use the rest. Sessions from loopback only count towards the total. The short `repo` commands (info, tree, blob, commit, branch, tag) and git LFS over SSH are not counted: they are bounded by the sessions per connection and the connection limits. Many clients behind one NAT, CI egress or non-loopback proxy address share the per-address cap and are refused with "too many git operations running" when they exceed it: raise `ssh.max_git_processes_per_ip`, or set it to `0`. An older `config.yaml` has none of these keys, so the defaults apply after the upgrade. `SOFT_SERVE_SSH_GIT_IDLE_TIMEOUT` sets the timeout from the environment.
- `SOFT_SERVE_ANON_ACCESS`: Overrides the `anon-access` setting (see [Authentication](#authentication))
- `SOFT_SERVE_ALLOW_KEYLESS`: Overrides the `allow-keyless` setting (see [Authentication](#authentication))
- `SOFT_SERVE_ADMIN_ONLY_CREATE`: Only server admins may create repositories. Owners and admin-access collaborators can no longer rename repositories, and anonymous access to names that do not exist yet is capped at read-only. Defaults to `false`. Access to existing repositories is not affected.
- `SOFT_SERVE_MAX_REPOS_PER_USER`: Maximum number of repositories each user may create. Server admins are exempt, and repositories created without an account count together as one user. Defaults to `0` (no limit).
- `SOFT_SERVE_MAX_PUSH_SIZE`: The largest push, in bytes, that may be sent over HTTP or SSH (default `5368709120`, 5 GiB). A larger push is refused; a gzip-compressed HTTP push is bounded after decompression. It also stops a `repo import` clone, and a mirror sync's fetch, once the repository is larger than this on disk (a mirror already over it fails to sync until the limit is raised). `0` means no limit. A value over 1 PiB (1125899906842624 bytes) is refused at startup. An older `config.yaml` has no `max_push_size` key, so the default applies after an upgrade.
- `SOFT_SERVE_FSCK_OBJECTS`: Check every object of a push (`receive.fsckObjects`) and refuse a push with a malformed one. Defaults to `false`, since repositories with a long history often hold objects that fail the checks and could not be pushed.
- `SOFT_SERVE_DEFAULT_PRIVATE`: Make repositories created without an explicit visibility (push-to-create, `repo create` and `repo import` without `--private`, `default_repo`) private. Defaults to `false`. When set, anonymous push-to-create is refused, and anonymous `repo create` and `repo import` need `--private=false`, since an anonymous user could not access the private repository.
- `SOFT_SERVE_DEFAULT_OBJECT_FORMAT`: Hash algorithm of repositories created empty (push-to-create, `repo create` without `--object-format`, `default_repo`): `sha1` or `sha256`. Defaults to `sha1`. See [SHA-256 Repositories](#sha-256-repositories).
- `SOFT_SERVE_DEFAULT_REPO`: Repository name to create on boot if missing
- `SOFT_SERVE_SSH_PUBLIC_KEY_AUTH_ALGORITHMS`: Comma-separated list of the signature algorithms accepted for client public key authentication. Empty means the secure defaults (see [SSH Algorithms](#ssh-algorithms))
- `SOFT_SERVE_DB_MAX_OPEN_CONNS`: The maximum number of open database connections. `0` (the default) means no limit. The pool keeps up to 2 idle connections
- `SOFT_SERVE_WEBHOOK_ALLOWED_HOSTS`: Comma-separated private or internal hosts, IP addresses or CIDR ranges (each with an optional port) that webhooks may be sent to (see [Repository webhooks](#repository-webhooks)). Defaults to empty: public addresses only.
- `SOFT_SERVE_SSH_CLIENT_ALLOWED_HOSTS`: Comma-separated ssh hosts, IP addresses or CIDR ranges (each with an optional port) that repositories may be imported from or mirrored (see `client_allowed_hosts` above). Defaults to empty: only server admins may import from or mirror ssh remotes.
- Upgrading: an entry of `ssh.client_allowed_hosts` or `webhook.allowed_hosts` (and of `SOFT_SERVE_SSH_CLIENT_ALLOWED_HOSTS` or `SOFT_SERVE_WEBHOOK_ALLOWED_HOSTS`) that ends in a colon with no port, such as `host:` or `[fd00::1]:`, or that has anything but a port after a bracketed address, such as `[fd00::1]x`, used to be read as the host alone. It is now an error and the server does not start. Drop the `:` to allow any port, or add the port.
- `SOFT_SERVE_LOG_FORMAT`, `SOFT_SERVE_LOG_TIME_FORMAT`, `SOFT_SERVE_LOG_PATH`: Log format, timestamp format and log file (`log.format`, `log.time_format`, `log.path`). An empty path logs to stderr

Every setting in `config.yaml` has one, named after its path: `ssh.listen_addr`
is `SOFT_SERVE_SSH_LISTEN_ADDR`, `git.enabled` is `SOFT_SERVE_GIT_ENABLED`.
List settings take a comma-separated value, except
`SOFT_SERVE_INITIAL_ADMIN_KEYS`, which takes one key (or key file path) per
line.

A few environment variables have no `config.yaml` setting:

- `SOFT_SERVE_DATA_PATH`: The data directory (see above). Defaults to `data`
- `SOFT_SERVE_CONFIG_LOCATION`: Path to an existing config file to use instead of `<data path>/config.yaml`. A relative path is relative to the directory `soft serve` starts in
- `SOFT_SERVE_DEBUG`: Set to `true` to log at debug level, including SSH authentication attempts
- `SOFT_SERVE_VERBOSE`: Set to `true`, together with `SOFT_SERVE_DEBUG`, to also log the caller, database queries, and each SSH session's client key and environment
- `SOFT_SERVE_NO_COLOR`: Set to `1` to turn off colors in the `soft` command's output and syntax coloring in `repo blob -c`

#### Removed settings

These settings are no longer read. A `config.yaml` or an environment that
still sets one works as before, except that the value is ignored, and the
server logs a warning at start naming the setting and what it does instead,
so that you can delete the line or unset the variable. A `config.yaml`
written by an earlier version holds most of them with their default values,
which give no warning, since the server does what they say:

| Setting | Environment variable | What the server does now |
|---|---|---|
| `ssh.kex_algorithms` | `SOFT_SERVE_SSH_KEX_ALGORITHMS` | offers the key exchanges x/crypto considers secure (see [SSH Algorithms](#ssh-algorithms)) |
| `ssh.ciphers` | `SOFT_SERVE_SSH_CIPHERS` | offers the ciphers x/crypto considers secure |
| `ssh.macs` | `SOFT_SERVE_SSH_MACS` | offers the MACs x/crypto considers secure, except `hmac-sha1` |
| `ssh.max_sessions` | `SOFT_SERVE_SSH_MAX_SESSIONS` | allows 10 sessions open at once on one connection, as OpenSSH's `MaxSessions` |
| `ssh.handshake_timeout` | `SOFT_SERVE_SSH_HANDSHAKE_TIMEOUT` | gives a client 2 minutes to finish the handshake and authenticate, as OpenSSH's `LoginGraceTime` |
| `db.max_idle_conns` | `SOFT_SERVE_DB_MAX_IDLE_CONNS` | keeps up to 2 idle database connections (database/sql's default) |
| `db.conn_max_lifetime` | `SOFT_SERVE_DB_CONN_MAX_LIFETIME` | reuses database connections without a time limit |
| `db.conn_max_idle_time` | `SOFT_SERVE_DB_CONN_MAX_IDLE_TIME` | keeps idle database connections without a time limit |
| `jobs.lfs_sweep` | `SOFT_SERVE_JOBS_LFS_SWEEP` | removes stale LFS temporary files hourly |
| `max_blob_size` | `SOFT_SERVE_MAX_BLOB_SIZE` | reads files up to 1 MiB into memory to display; `repo blob --raw` streams larger ones |

A server that set `ssh.kex_algorithms` or `ssh.macs` to let a client limited
to SHA-1 key exchange or MACs connect now refuses that client.

#### SSH Algorithms

The SSH server offers the key exchange algorithms, ciphers and MACs that
[golang.org/x/crypto/ssh](https://pkg.go.dev/golang.org/x/crypto/ssh#SupportedAlgorithms)
considers secure, minus `hmac-sha1`. With the current x/crypto that is:

- key exchange: `mlkem768x25519-sha256`, `curve25519-sha256` (and its alias `curve25519-sha256@libssh.org`), `ecdh-sha2-nistp256`, `ecdh-sha2-nistp384`, `ecdh-sha2-nistp521`, `diffie-hellman-group14-sha256`, `diffie-hellman-group16-sha512`, `diffie-hellman-group-exchange-sha256`
- ciphers: `aes128-gcm@openssh.com`, `aes256-gcm@openssh.com`, `chacha20-poly1305@openssh.com`, `aes128-ctr`, `aes192-ctr`, `aes256-ctr`
- MACs: `hmac-sha2-256-etm@openssh.com`, `hmac-sha2-512-etm@openssh.com`, `hmac-sha2-256`, `hmac-sha2-512`
- public key authentication: `ssh-ed25519`, `sk-ssh-ed25519@openssh.com`, `sk-ecdsa-sha2-nistp256@openssh.com`, `ecdsa-sha2-nistp256`, `ecdsa-sha2-nistp384`, `ecdsa-sha2-nistp521`, `rsa-sha2-256`, `rsa-sha2-512`

Builds with Go 1.27 or later also accept the ML-DSA keys `ssh-mldsa-44`,
`ssh-mldsa-65` and `ssh-mldsa-87`, and the hybrid ML-DSA/Ed25519 key
`ssh-mldsa44-ed25519`, for public key authentication.

Earlier versions offered x/crypto's defaults, which also include the SHA-1
based `diffie-hellman-group14-sha1`, `hmac-sha1` and `hmac-sha1-96`, and
accepted SHA-1 `ssh-rsa` and `ssh-dss` signatures for public key
authentication. RSA keys still work: clients sign with `rsa-sha2-256` or
`rsa-sha2-512`, as OpenSSH has done since 7.2 (and OpenSSH 8.8 itself
refuses `ssh-rsa`). DSA keys can no longer authenticate. A config that still
lists `ssh-dss` in `ssh.public_key_auth_algorithms` now stops the server at
startup with an error saying so: remove it from the list. The key exchanges,
ciphers and MACs are fixed. The signature algorithms accepted for public key
authentication can be set with `ssh.public_key_auth_algorithms`
(or `SOFT_SERVE_SSH_PUBLIC_KEY_AUTH_ALGORITHMS`). That list replaces the
default rather than adding to it, and a name x/crypto does not implement
stops the server at startup.

**Older clients.** The host key Soft Serve Plus generates by default is
Ed25519, and the clients we checked that can verify an Ed25519 host key all
agree on the defaults: OpenSSH 6.6 and later (Ed25519 arrived in 6.5),
libssh2 1.10 (Ubuntu 22.04), and the maintained JSch fork
(`com.github.mwiede:jsch`) on Java 15 or later. Clients without Ed25519 host
key support cannot verify the default host key, with or without this
setting: OpenSSH before 6.5, libssh2 1.8 (Ubuntu 18.04 and 20.04, used by
libgit2 based tools there), and the original JCraft JSch up to 0.1.55. With
an RSA host key (`ssh.key_path`), libssh2 1.8 and JSch 0.1.55 do connect
with the defaults, using `diffie-hellman-group-exchange-sha256` (or ECDH for
JSch), `aes128-ctr` and `hmac-sha2-256`. The host key also signs the tokens
from `ssh … jwt` and git-lfs over SSH, as EdDSA for Ed25519, RS256 for RSA
and ES256, ES384 or ES512 for ECDSA, so these keep working with any of the
host key types the server accepts: an unencrypted Ed25519, RSA or ECDSA key;
with any other, `soft serve` refuses to start. The server reads the host
key at start, so a replaced key takes effect at the next start, for SSH and
for tokens alike, and invalidates tokens issued before.

Authenticating with an RSA user key needs a client that signs with
`rsa-sha2-256` or `rsa-sha2-512`: OpenSSH 7.2 and later, libssh2 1.11 and
later, and the maintained JSch fork. Older clients, such as libssh2 before
1.11 and the original JCraft JSch, sign with `ssh-rsa` only, so with an RSA
key they need `ssh-rsa` appended as below, or a key of another type they
support.

A client limited to SHA-1 key exchange or MACs is refused. A client limited
to `ssh-rsa` signatures is refused too, unless `ssh-rsa` is appended to the
default list of public key authentication algorithms. Listing only a few
algorithms would drop the rest for every client:

```yaml
ssh:
  public_key_auth_algorithms:
    - "ssh-ed25519"
    - "sk-ssh-ed25519@openssh.com"
    - "sk-ecdsa-sha2-nistp256@openssh.com"
    - "ecdsa-sha2-nistp256"
    - "ecdsa-sha2-nistp384"
    - "ecdsa-sha2-nistp521"
    - "rsa-sha2-256"
    - "rsa-sha2-512"
    - "ssh-rsa" # legacy, appended
```

Add the `ssh-mldsa-*` and `ssh-mldsa44-ed25519` names from the note above to
the `public_key_auth_algorithms` list if your build accepts them and you want
to keep them.

#### Database Configuration

Soft Serve Plus supports both SQLite and Postgres for its database. Like all other Soft Serve Plus settings, you can change the database _driver_ and _data source_ using either `config.yaml` or environment variables. The default config uses SQLite as the default database driver.

To use Postgres as your database, first create a Soft Serve Plus database:

```sh
psql -h<hostname> -p<port> -U<user> -c 'CREATE DATABASE soft_serve'
```

Then set the database _data source_ to point to your Postgres database. For instance, if you're running Postgres locally, using the default user `postgres` and using a database name `soft_serve`, you would have this config in your config file or environment variable:

```
db:
  driver: "postgres"
  data_source: "postgres://postgres@localhost:5432/soft_serve?sslmode=disable"
```

Environment variables equivalent:

```sh
SOFT_SERVE_DB_DRIVER=postgres \
SOFT_SERVE_DB_DATA_SOURCE="postgres://postgres@localhost:5432/soft_serve?sslmode=disable" \
soft serve
```

You can specify a database connection password in the _data source_ url. For example, `postgres://myuser:dbpass@localhost:5432/my_soft_serve_db`.

A data source that cannot be parsed is reported without its text, so a
password in it never reaches the log. Percent-encode special characters in a
URL password, and quote a key=value password that has spaces.

Soft Serve Plus always sets the session `TimeZone` to UTC, overriding any
`timezone` in the data source and the server's default, because it stores
times in UTC.

It also runs every transaction in `READ COMMITTED`, whatever
`default_transaction_isolation` the server, database, role or data source
sets. The per-repository and per-user limits lock a row and then count, and
only `READ COMMITTED` lets the count see what the previous holder of the lock
committed. A deployment that set `REPEATABLE READ` or `SERIALIZABLE` as the
default gets `READ COMMITTED` for Soft Serve Plus's transactions from this
version on.

By default the connection pool has no limit on open connections, so a burst
of requests can use up Postgres' `max_connections`. Set `db.max_open_conns`
to bound it; requests beyond the limit wait for a free connection:

```
db:
  driver: "postgres"
  data_source: "postgres://postgres@localhost:5432/soft_serve?sslmode=disable"
  max_open_conns: 20
```

The same setting applies to SQLite, whose default is unchanged: writers
already take turns through `BEGIN IMMEDIATE` and `busy_timeout`, so SQLite
needs no limit.

Upgrading a SQLite database: foreign keys are now always enforced. A data
source that turns them off (`_pragma=foreign_keys(0)`, `_fk=0` or
`_foreign_keys=0`) is refused at start, so remove that setting. A database
that was used with foreign keys off can hold rows that refer to deleted ones,
such as the keys of a deleted user or the webhooks of a deleted repository.
The first start of this version removes them before it migrates, and logs a
count per table, with the ids of removed keys, access tokens and webhooks. A
repository whose owner was deleted is given to the first admin instead, and
each one is logged by name with its former owner's id. If there is no admin,
the start stops with an error that names those repositories and changes
nothing. Make a user an admin, then start again:

- with the previous version running, before upgrading, as an admin with a key
  listed in `initial_admin_keys` (no user in the database is an admin):
  `ssh -p 23231 localhost user set-admin USERNAME true`;
- with the server stopped, on the database file that `db.data_source` names
  (`soft-serve.db` in the data directory by default):
  `sqlite3 soft-serve.db "UPDATE users SET admin = 1 WHERE username = 'USERNAME'"`;
- with no users at all, stop the server and add an admin:
  `sqlite3 soft-serve.db "INSERT INTO users (username, admin, updated_at) VALUES ('admin', 1, CURRENT_TIMESTAMP)"`.

The error names the database file in place of `soft-serve.db`, quoted for
the shell when it needs to be. Postgres has always enforced foreign keys, so a
Postgres database holds no such rows.

SQLite runs in write-ahead logging (WAL) mode, unless `db.data_source` sets
another `journal_mode`. In SQLite's own default, the rollback journal, a
commit locks the database while it writes and syncs. Every read waits for it,
and gives up after the busy timeout with "database is locked"; on a slow disk
a few commits in a row are enough. With WAL, reads go on during a write. WAL
puts two conditions on the data directory:

- it is on a local disk. WAL shares its index through a memory-mapped `-shm`
  file, which network file systems such as NFS or SMB do not support. Local
  disks on Linux, macOS and Windows are fine. On a network file system, add
  `&_pragma=journal_mode(DELETE)` to `db.data_source` before upgrading, that
  is, before the first start of this version: that start switches an
  existing database to WAL;
- backups include the `-wal` file. Copy `soft-serve.db`, `soft-serve.db-wal`
  and `soft-serve.db-shm` together while the server is stopped, or use
  `sqlite3 soft-serve.db ".backup backup.db"` while it runs. A copy of
  `soft-serve.db` alone can miss the latest writes.

The mode is stored in the database file: an existing database switches to
WAL on the first start of this version, and the `-wal` and `-shm` files
appear next to it. To switch back, add `&_pragma=journal_mode(DELETE)` to
`db.data_source` and restart the server. The database file and its directory
must be writable by the server, even for a server that only reads: a
read-only database file no longer opens with the default data source.

#### LFS Configuration

Soft Serve Plus supports both Git LFS [HTTP](https://github.com/git-lfs/git-lfs/blob/main/docs/api/README.md) and [SSH](https://github.com/git-lfs/git-lfs/blob/main/docs/proposals/ssh_adapter.md) protocols out of the box, there is no need to do any extra set up.

Use the `lfs` config section to customize your Git LFS server.

> **Note**: The pure-SSH transfer is disabled by default.

Without it, Git LFS over an SSH remote asks `git-lfs-authenticate` for an HTTP
token, which is issued for an account. A key that belongs to no account,
even one with anonymous read access, is refused with an error that says so;
use an HTTP(S) remote for LFS instead, or register the key.

#### Maintenance Commands

`soft admin` runs maintenance against the data directory and database from
the same configuration as `soft serve`:

- `soft admin migrate`: Apply pending database migrations. `soft serve` also
  does this on start.
- `soft admin rollback`: Roll the database back by one migration.
- `soft admin sync-hooks`: Write the generated git hooks of every repository
  again, for example after moving the `soft` binary or the data directory.
  `soft serve --sync-hooks` does the same before starting the server. A
  repository whose directory is missing is skipped with a warning, and one
  whose hooks cannot be written does not stop the others.

These commands refuse to run when the data directory, or the SQLite database,
does not exist: only `soft serve` creates them. Run them with the same
`SOFT_SERVE_DATA_PATH` as the server; a shell without it uses `./data`.

#### Health checks

The HTTP server answers two paths with no authentication, for load
balancers, Kubernetes probes and the image's health check (see
[docker.md](https://github.com/VitaliiLazebnyi/soft-serve-plus/blob/main/docker.md#health-check)):

- `/livez`: `200` while the HTTP server is running;
- `/readyz`: `200` when the database also answers a ping, `503` when it
  does not. The ping's result is reused for a second, so probes do not
  each take a database connection.

#### Stopping the server

On SIGINT or SIGTERM, `soft serve` stops accepting connections and gives
the clones, pushes and SSH sessions in flight 5 seconds to finish. It then
cuts off whatever is still running and exits with status 0: a transfer cut
off this way is not an error of the server. Webhook deliveries already
queued get up to a minute more; a second SIGINT or SIGTERM stops that
wait, and cuts off the 5 seconds if they still run. Events that arrive during
shutdown, and deliveries still queued when the minute is over, are recorded as
undelivered (for up to 10 seconds more), so they can be redelivered; a second
signal records nothing. SIGHUP does not stop the server: it reloads the TLS certificate, if
one is set.

## Server Access

Soft Serve Plus at its core manages your server authentication and authorization. Authentication verifies the identity of a user, while authorization determines their access rights to a repository.

To manage the server users, access, and repos, you can use the SSH command line interface.

Try `ssh localhost -i ~/.ssh/id_ed25519 -o IdentitiesOnly=yes -p 23231 help` for more info. Make sure
you use your key here.

> **Note** The `IdentitiesOnly` option is used to prevent SSH from using any
> other keys in your `~/.ssh` directory. This is useful when you have multiple
> keys, and you want to use a specific key for Soft Serve Plus.

For ease of use, instead of specifying the key, port, and hostname every time
you SSH into Soft Serve Plus, add your own Soft Serve Plus instance entry to your SSH
config. For instance, to use `ssh soft` instead of typing `ssh localhost -i
~/.ssh/id_ed25519 -o IdentitiesOnly=yes -p 23231`, we can define a `soft` entry in our SSH config
file `~/.ssh/config`.

```conf
Host soft
  HostName localhost
  Port 23231
  IdentityFile ~/.ssh/id_ed25519
  IdentitiesOnly yes
```

Now, we can do `ssh soft` to SSH into Soft Serve Plus. Since `git` is also aware of
this config, you can use `soft` as the hostname for your clone commands.

```sh
git clone ssh://soft/dotfiles
# make changes
# add & commit
git push origin main
```

> **Note** The `-i` and `-o` parts will be omitted in the examples below for brevity. You
> can add your server settings to your sshconfig for quicker access.

### Authentication

Everything that needs authentication is done using SSH. Make sure you have
added an entry for your Soft Serve Plus instance in your `~/.ssh/config` file.

By default, Soft Serve Plus gives read-only permission to anonymous connections to
any of the above protocols. This is controlled by two settings `anon-access`
and `allow-keyless`.

- `anon-access`: Defines the access level for anonymous users. Available
  options are `no-access`, `read-only`, `read-write`, and `admin-access`.
  Default is `read-only`.
- `allow-keyless`: Whether to allow connections that don't use keys to pass.
  Setting this to `false` would disable SSH keyboard-interactive logins and
  anonymous HTTP and Git protocol connections. Default is `true`.

```sh
$ ssh -p 23231 localhost settings
Manage server settings

Usage:
  ssh -p 23231 localhost settings [command]

Available Commands:
  allow-keyless Set or get allow keyless access to repositories
  anon-access   Set or get the default access level for anonymous users

Flags:
  -h, --help[=true|false]   help for settings

Use "ssh -p 23231 localhost settings [command] --help" for more information about a command.
```

> **Note** These settings can only be changed by admins.

When `allow-keyless` is disabled, connections that don't use SSH Public Key
authentication will get denied. This means anonymous cloning over HTTP(s) or
git:// will get denied; HTTP requests with an access token still work. It does
not restrict SSH to registered users: a client that offers any public key,
registered or not, is still let in with `anon-access`. To keep unregistered
keys out, set `anon-access` to `no-access`.

Meanwhile, `anon-access` controls the access level granted to connections that
use SSH Public Key authentication but are not registered users. The default
setting for this is `read-only`. This will grant anonymous connections that use
SSH Public Key authentication `read-only` access to public repos.

`anon-access` is also used in combination with `allow-keyless` to determine the
access level for HTTP(s) and git:// clone requests.

#### Local/dev bootstrap

`anon-access` and `allow-keyless` are normally admin-only runtime settings,
which means scripting a fully open server from a cold start would otherwise
require booting with an admin key, waiting for the server to come up, then
SSHing in as that admin to run `settings` commands. For local development
tooling (e.g. standing up a throwaway Git remote for something like Argo CD
to pull from in a dev environment), you can instead set the `SOFT_SERVE_ANON_ACCESS`
and `SOFT_SERVE_ALLOW_KEYLESS` environment variables (or the equivalent
`anon_access`/`allow_keyless` `config.yaml` fields) to grant full,
unauthenticated access from the moment the server starts, with no admin key
and no `settings` command required:

```sh
SOFT_SERVE_ANON_ACCESS=admin-access \
SOFT_SERVE_ALLOW_KEYLESS=true \
  soft serve
```

> **Warning** This grants anyone who can reach the server full admin access
> with no authentication at all. It is intended strictly for local/dev use on
> a machine or network you trust — never expose a server configured this way
> to an untrusted network. The server logs a warning banner on startup
> whenever this combination is active.
>
> Unlike the `settings` command, these overrides always take precedence over
> the database for as long as they're set — not just on first run. If you
> also try to tighten access via `ssh soft settings ...` while an override is
> active, the change is saved but has no effect until the override is
> removed; the `settings` command will warn you when this happens.

#### SSH

Soft Serve Plus doesn't allow duplicate SSH public keys for users. A public key can be associated with one user only. This makes SSH authentication simple and straight forward, add your public key to your Soft Serve Plus user to be able to access Soft Serve Plus.

#### HTTP

HTTP serves git's smart protocol, which every git since 1.6.6 uses. The old
dumb protocol is not served: its requests (`info/refs` without a smart
`?service=`, `HEAD`, `objects/...`), such as those of a client run with
`GIT_SMART_HTTP=0`, are refused: GET and HEAD requests are answered `403`
with no caching.

You can generate user access tokens through the SSH command line interface. Access tokens can have an optional expiration date. Creating a token removes the user's expired tokens, which then no longer show in `token list`, and a user can have at most 100 of the tokens that remain; creating another is refused until one is deleted. Use your access token as the HTTP Basic username or password to access your Soft Serve Plus repos through HTTP.

There is no password login over HTTP: HTTP Basic credentials must carry an
access token, as the username or as the password. With the token as the
password, any username works: the token decides the user. Any other
password is refused at once, without being checked.

```sh
# Create a user token
ssh -p 23231 localhost token create 'my new token'
ss_1234abc56789012345678901234de246d798fghi

# Or with an expiry date
ssh -p 23231 localhost token create --expires-in 1y 'my other token'
ss_98fghi1234abc56789012345678901234de246d7

# List your tokens: ID, name, when each was created and when it expires
ssh -p 23231 localhost token list

# Delete one by its ID
ssh -p 23231 localhost token delete 2
```

Now you can access repos that require `read-write` access. Give git the token
as the password (with any username) through a credential helper, so it is not
stored in the remote URL:

```sh
git clone http://localhost:23232/my-private-repo.git my-private-repo
# When prompted, enter any username and the token as the password.
# Your credential helper (e.g. osxkeychain, manager, libsecret) remembers it.
# Make changes and push
```

`ssh … jwt REPOSITORY...` prints a JSON Web Token instead: signed with the
server's SSH host key, valid for one hour and only for the repositories it
names. Send it as `Authorization: Bearer <token>`; git-lfs gets one the same
way over SSH (`git-lfs-authenticate`).

```sh
ssh -p 23231 localhost jwt my-private-repo
```

You can also put the token in the URL as the username
(`http://ss_98fg…@localhost:23232/my-private-repo.git`), but avoid it: the URL
ends up in `.git/config` and shell history, and some git builds (for example
Homebrew git on macOS) drop credentials embedded in the URL and then fail to
push.

### Authorization

Soft Serve Plus offers a simple access control. There are four access levels,
no-access, read-only, read-write, and admin-access.

`admin-access` has full control of the server and can make changes to users and repos.
Given to a collaborator, it only applies to that repo.

`read-write` access can push to repos and change their content and metadata.
Deleting or renaming a repo, changing whether it is private, and managing its
webhooks need `admin-access` to that repo, which its owner always has. With
`anon-access: read-write`, anonymous users can push to public repos but can't
delete, rename or change the visibility of any of them.

`read-only` can read public repos.

On a public repo, `anon-access` is a floor for everyone: registered users and
collaborators never get less than an anonymous caller would, so with
`anon-access: read-write` every user can push to public repos, and a
`read-only` collaborator on a public repo has read-write. Registered users
always have at least `read-only` on public repos. On a private repo,
`anon-access` does not apply: only the owner, collaborators (at their own
level) and admins have access.

`no-access` denies access to all repos.

## User Management

Admins can manage users and their keys using the `user` command. Once a user is
created and has access to the server, they can manage their own keys and
settings.

To create a new user simply use `user create`:

```sh
# Create a new user
ssh -p 23231 localhost user create beatrice

# Add user keys
ssh -p 23231 localhost user add-pubkey beatrice ssh-rsa AAAAB3Nz...
ssh -p 23231 localhost user add-pubkey beatrice ssh-ed25519 AAAA...

# Create another user with public key
ssh -p 23231 localhost user create frankie '-k "ssh-ed25519 AAAATzN..."'

# Need help?
ssh -p 23231 localhost user help
```

Once a user is created, they get `read-only` access to public repositories.
They can also create new repositories on the server.

Users can manage their keys using the `pubkey` command:

```sh
# List user keys
ssh -p 23231 localhost pubkey list

# Add a key (see below for the proof it needs)
printf %s USERNAME | ssh-keygen -Y sign -n pubkey-add@soft-serve-plus -f ~/.ssh/id_new |
  ssh -p 23231 localhost pubkey add "$(cat ~/.ssh/id_new.pub)"

# Remove a key
ssh -p 23231 localhost pubkey remove "$(cat ~/.ssh/id_old.pub)"

# Wanna change your username?
ssh -p 23231 localhost set-username yolo

# To display user info
ssh -p 23231 localhost info
```

`pubkey add` asks for proof that you hold the private half of the key you add,
so nobody can attach a key that is not theirs, such as one published on a code
host, and later sign in as its holder or receive what is meant for them. The
proof is an SSH signature (SSHSIG) made with the new key:

- the namespace is `pubkey-add@soft-serve-plus`;
- the message is your username, as `info` prints it, with or without one
  trailing newline.

`ssh-keygen -Y sign` (OpenSSH 8.1 or later) makes it, reading the message from
its input and writing the signature to its output. Pipe the signature into
`pubkey add`, connected as you are now (with a key already on your account):

```sh
printf %s alice | ssh-keygen -Y sign -n pubkey-add@soft-serve-plus -f ~/.ssh/id_new |
  ssh -p 23231 localhost pubkey add "$(cat ~/.ssh/id_new.pub)"
```

Without a valid signature, `pubkey add` fails and says how to make one. It
reads the signature from its input, so run it without `-t`: with a terminal
it fails at once instead of waiting. Server admins need no proof, for their
own keys or with `user add-pubkey` for others. A key already attached to an
account, yours or another one, is refused with the same error, which does not
say whose it is. `pubkey add` also fails once the key your session signed in
with has been removed from your account.

`pubkey remove` refuses to remove the key your session signed in with
(connect with another of your keys to remove it) and your last key (add
another first, or ask an admin to remove the account).

Keys listed in `initial_admin_keys` get extra care:

- Only an admin can attach a listed key to an account (`user add-pubkey
  USERNAME KEY`). A non-admin running `pubkey add` with one gets an error
  saying the key is listed in `initial_admin_keys`. If you are a new admin
  whose key was just listed, ask an existing admin to attach it, or log in
  with that key: it already has admin rights from the config.
- If a listed key belongs to a non-admin account (for example, someone
  added it before `pubkey add` asked for proof, or before it was listed), the
  server refuses SSH sessions with that
  key and logs a warning. The error names the account. If the account is
  the key holder's own, make it an admin with `user set-admin USERNAME
  true`; otherwise remove the key from it with `user remove-pubkey USERNAME
  KEY` (and attach it to the right account with `user add-pubkey`). HTTP
  access is not affected: it is admin only for accounts with the admin
  flag.

To promote an existing user, run `user set-admin USERNAME true`. Listing
their key in `initial_admin_keys` alone locks them out over SSH until you
do.

## Repositories

You can manage repositories using the `repo` command.

```sh
# Run repo help
$ ssh -p 23231 localhost repo help
Manage repositories

Usage:
  ssh -p 23231 localhost repo [command]

Aliases:
  repo, repos, repository, repositories

Available Commands:
  blob         Print out the contents of file at path
  branch       Manage repository branches
  collab       Manage collaborators
  commit       Print out a commit and its diff
  create       Create a new repository
  delete       Delete a repository
  description  Set or get the description for a repository
  hidden       Hide or unhide a repository
  import       Import a new repository from remote
  info         Get information about a repository
  list         List repositories
  mirror       Set or get a repository mirror property
  private      Set or get a repository private property
  project-name Set or get the project name for a repository
  rename       Rename an existing repository
  tag          Manage repository tags
  tree         Print repository tree at path
  webhook      Manage repository webhooks

Flags:
  -h, --help[=true|false]   help for repo

Use "ssh -p 23231 localhost repo [command] --help" for more information about a command.
```

Each `repo` command needs a level of access to the repository (see
[Authorization](#authorization)): commands that only read it, such as `info`,
`tree` and `blob`, need `read-only`; `create` and `import`, changing its
branches, tags or metadata, and listing or changing its collaborators need
`read-write`; and deleting or renaming it, changing whether it is private, and
managing its webhooks need `admin-access`. Unless you are a server admin, you
can only give a collaborator an access level up to your own, and you can't
remove or change a collaborator whose level is higher than yours.

### Creating Repositories

To create a repository, first make sure you are a registered user. Use the
`repo create <repo>` command to create a new repository:

```sh
# Create a new repository
ssh -p 23231 localhost repo create icecream

# Create a repo with description
ssh -p 23231 localhost repo create icecream '-d "This is an Ice Cream description"'

# ... and project name
ssh -p 23231 localhost repo create icecream '-d "This is an Ice Cream description"' '-n "Ice Cream"'

# I need my repository private!
ssh -p 23231 localhost repo create icecream -p '-d "This is an Ice Cream description"' '-n "Ice Cream"'

# Help?
ssh -p 23231 localhost repo create -h
```

Or you can add your Soft Serve Plus server as a remote to any existing repo, given
you have write access, and push to remote:

```
git remote add origin ssh://localhost:23231/icecream
```

After you’ve added the remote just go ahead and push. If the repo doesn’t exist
on the server it’ll be created.

```
git push origin main
```

By default, new repositories are public: a pushed repository, and one made
by `repo create` or `repo import` without `--private` (`-p`). An admin can set
`default_private: true` (`SOFT_SERVE_DEFAULT_PRIVATE`) to make them private
unless created with `--private=false`; see
[Server Configuration](#server-configuration). The TUI marks every repository
as private (🔒) or public (🌐), and `repo info` and `repo private` print it.
`repo info` prints the description and project name on one line each: line breaks in them are shown as spaces, so a description cannot print a field of its own.

Over HTTP, git creates the repository with one request and pushes with the
next, so a push that fails or never arrives would leave an empty repository
behind. Soft Serve Plus removes a repository created this way if its push fails
without writing any ref, or if nothing has reached it for 10 minutes and it
still has none. It is kept if anything was done with it meanwhile: a
collaborator, webhook, LFS object or LFS lock added, or its description, project
name, visibility, hidden flag, mirror flag or owner changed, or the name now
belongs to a different repository. It is also kept if a push or LFS upload to it
over SSH is running when the removal comes due. Which repositories are waiting
for their push is only kept in memory, so one still waiting when the server
restarts is kept empty; delete it with `repo delete` if it is not wanted.

Over SSH, git creates the repository and pushes in one session. If that push
fails without writing any ref, the repository is removed at once, under the
same rules: it is kept if it was used meanwhile, or if another push or LFS
upload to it is running.

### SHA-256 Repositories

Soft Serve Plus serves SHA-256 repositories (`git init --object-format=sha256`)
and SHA-1 ones side by side. Every repository keeps the hash algorithm it was
created with; git cannot convert one.

```sh
# Create a SHA-256 repository
ssh -p 23231 localhost repo create icecream --object-format sha256

# Or a SHA-1 one, whatever the server's default
ssh -p 23231 localhost repo create legacy --object-format sha1
```

A repository created without `--object-format`, by push-to-create or by
`default_repo` uses the server's `default_object_format`
(`SOFT_SERVE_DEFAULT_OBJECT_FORMAT`), `sha1` unless set. git cannot tell the
server the format of a repository it is about to push before the server
creates it, so push-to-create only works from a repository of the default
format; create a repository of the other format with `repo create
--object-format` first. A push over SSH that creates a repository prints a
hint saying which format it got and how to create it in the other one. Over
HTTP git hangs up before the server can say anything, so there is no hint. An imported or mirrored repository keeps the format of
its source.

A push between repositories of different formats fails: git reports that the
receiving end does not support the repository's hash algorithm. Clones of a
SHA-256 repository are SHA-256, and need git 2.29 or later; webhooks, `repo
commit`, `repo tree`, `repo blob`, the TUI and branch and tag deletes show its
64-digit object IDs, and a deleted branch or tag reports a 64-zero `after`.

### Nested Repositories

Repositories can be nested too:

```sh
# Create a new nested repository
ssh -p 23231 localhost repo create my-team/icecream

# Or ...
git remote add soft ssh://localhost:23231/my-team/icecream
git push soft main
```

A new repository name has at most 32 path segments (`a/b/c` has three), so a
request with a deep package path costs a bounded amount of work. The server
resolves a `go get` path only within its first 32 segments, so a repository
nested deeper, created before this limit, is found only when the import path
names the repository itself; a bearer token for such a repository gets 403 on
the `go get` paths of its subpackages.

### Go modules

The HTTP server answers `go get` (requests with `?go-get=1`), so a repository
can hold a Go module whose import path is the host and path of
`http.public_url` followed by the repository name, for example
`git.example.com/my-team/icecream` with `public_url: https://git.example.com`.
The answer points the go command at the repository over HTTP, and a package
path inside it (`git.example.com/my-team/icecream/cone`) resolves to the
closest repository above it that the caller can read. Private repositories
need credentials, as for git (for example in `~/.netrc`), and `GOPRIVATE` set
to the host, so the go command does not ask the public proxy and checksum
database.

### Mirrors

You can also *import* repositories from any public remote. Use the `repo import` command.

```sh
ssh -p 23231 localhost repo import soft-serve-plus https://github.com/VitaliiLazebnyi/soft-serve-plus
```

Use `--mirror` or `-m` to mark the repository as a *pull* mirror. A mirror is synced on the `mirror_pull` schedule, and its syncs have the same transfer limits as an import: an HTTP transfer that stays below 1000 bytes a second for five minutes is aborted, and so is an ssh connection that takes more than 30 seconds to set up or whose server stops answering for a minute. A large remote that sends nothing for five minutes while it prepares the pack can fail its syncs this way. The sync of one mirror, its fetches and its LFS objects together, is given up after an hour; the next run starts it again. A sync fetches every ref of the remote (`+refs/*:refs/*`, as `git clone --mirror` does), so a repository imported without `--mirror` and turned into one with `repo mirror <repo> true` follows its remote too. That includes refs a plain clone leaves out, such as GitHub's `refs/pull/*`, so such a repository can grow considerably on its first sync. A mirror has exactly one remote: each sync prunes what the remote does not have, so a second remote would delete the first one's refs, and `repo mirror <repo> true` and the sync both refuse a repository with more. `repo info` shows when a mirror last synced successfully, its LFS objects included, and, to collaborators with write access and admins, the error of its last sync if it failed. A mirror whose remote lacks some LFS objects therefore keeps an old last sync time, with the error saying how many are missing, even though its refs are current. A sync stopped by a server shutdown, or by running out of time, sends git SIGTERM, on which git removes its lock files. On Windows git is killed instead, and a fetch killed while it updated refs can leave `*.lock` files (`packed-refs.lock`, `refs/.../*.lock`) in the mirror's repository directory; its later syncs then fail with "File exists" until an operator, with the server stopped or the mirror switched off, deletes those lock files. They are not removed automatically, as one left by a killed git cannot be told from one a running git holds.

Use `--lfs` to fetch the repository's Git LFS objects too, from the endpoint the remote implies, or `--lfs-endpoint <url>` to name one. Objects are fetched over http or https only: an import that asks for them from an ssh or scp-style remote without an http(s) `--lfs-endpoint` is refused.

An import runs while the `repo import` command does: closing the session, or stopping the server, stops it and removes what it had created. An import is also given up after an hour, and is aborted by the same transfer limits as a mirror sync (see above). The server runs at most 16 imports at once, and each user at most 2 (server admins are exempt from the per-user cap); beyond that `repo import` is refused until one finishes.

A mirror is read-only: its branches and tags follow the remote, so the next sync would undo any change made here. Pushes over SSH and HTTP, and `repo branch delete` / `repo tag delete`, are refused on a mirror, even for admins, until a repository admin turns mirroring off with `repo mirror <repo> false`. As with `repo private`, only repository admins can change the mirror and hidden flags (`repo mirror <repo> true|false`, `repo hidden <repo> true|false`); read-write collaborators get `unauthorized`.

Imports and mirror syncs over http, https and `git://` connect to the remote
directly. They ignore any proxy set for the server, whether through
`http_proxy`, `https_proxy`, `all_proxy`, `GIT_PROXY_COMMAND`, or `http.proxy`
(including URL-scoped `http.<url>.proxy`), `remote.<name>.proxy` and
`core.gitProxy` in its git configuration, since a proxy would resolve the
remote's host name itself and could reach internal addresses the import check
refuses. Webhooks and Git LFS transfers never use a proxy either.

Imports and mirror syncs need git 2.37 or newer on the server. Older git cannot pin an http(s) remote to the address the server checked, so a remote could be pointed at an internal address after the check; with such a git, imports and mirror syncs are refused and the reason is logged. The version is checked once, when the server starts, so restart it after upgrading git.

A `git://` remote is pinned the same way: git is told to connect to the
address the server checked instead of looking the name up again, so the
request it sends names that address (`host=<IP>`) rather than the host name.

Upgrading: a `git://` remote must now have the form `git://host[:port]/path`.
Mirrors stored with a user name (`git://user@host/...`) or without a path
fail this check, and their syncs are skipped with a warning in the log until
the remote is corrected. A git daemon that serves different repositories by
virtual host (`--interpolated-path` with `%H`) now sees the remote's address
rather than its name, and may serve a different repository or none.

When a mirror uses Git LFS, each sync only scans the history it fetched since the last sync that stored every LFS object, and once a day it scans the whole history to fetch object files that went missing. Deleting `<data_path>/lfs/<repo id>/scanned-refs` makes the next sync scan the whole history.

### Deleting Repositories

You can delete repositories using the `repo delete <repo>` command.

```sh
ssh -p 23231 localhost repo delete icecream
```

A repository directory without a database row, which a crash or a failed
removal can leave behind, is not served, and `repo delete` reports its name as
not found and leaves it alone. The server lists such directories in its log
when it starts; move them away or remove them by hand to free their names.

A delete renames the repository's directory to `.deleted-<id>-<time>` before
removing it, so the name is free at once. If the removal fails, or the server
stops before it runs, the leftover directory is removed at the next start-up
and, once it is an hour old, by an hourly job; failures are logged. A
repository name cannot have a path segment of that form.

### Renaming Repositories

Use the `repo rename <old> <new>` command to rename existing repositories.

```sh
ssh -p 23231 localhost repo rename icecream vanilla
```

### Repository Collaborators

Sometimes you want to restrict write access to certain repositories. This can
be achieved by adding a collaborator to your repository.

Use the `repo collab <command> <repo>` command to manage repo collaborators.

```sh
# Add collaborator to soft-serve-plus
ssh -p 23231 localhost repo collab add soft-serve-plus frankie

# Add collaborator with a specific access level
ssh -p 23231 localhost repo collab add soft-serve-plus beatrice read-only

# Remove collaborator
ssh -p 23231 localhost repo collab remove soft-serve-plus beatrice

# List collaborators and their access levels
ssh -p 23231 localhost repo collab list soft-serve-plus
```

A `read-write` collaborator can push and edit the repo's branches, tags and
metadata, and list its collaborators. Only the owner, server admins and
`admin-access` collaborators can delete or rename the repo, change whether it
is private, add or remove collaborators, or manage its webhooks.

### Repository Metadata

You can also change the repo's description, project name, whether it's private,
etc using the `repo <command>` command.

```sh
# Set description for repo
ssh -p 23231 localhost repo description icecream "This is a new description"

# Hide repo from listing
ssh -p 23231 localhost repo hidden icecream true

# List repository info (branches, tags, description, etc)
ssh -p 23231 localhost repo info icecream
```

To make a repository private, use `repo private <repo> [true|false]`. Private
repos can only be accessed by admins and collaborators.

```sh
ssh -p 23231 localhost repo private icecream true
```

Upgrading: Soft Serve Plus no longer writes a repository's `description` and
`git-daemon-export-ok` files; the description and the visibility live in the
database only. At every start-up the server removes every
`git-daemon-export-ok` file in its repository directories, whether an older
version or an operator made it, so a stock `git daemon` or cgit pointed at the
data directory exports nothing on its own any more: give it
`--export-all` or its own configuration if you rely on it, keeping in mind
that it does not know which repositories are private. The `description` file
of a new repository keeps git's template text.

### Repository Branches & Tags

Use `repo branch` and `repo tag` to list, and delete branches or tags. You can
also use `repo branch default` to set or get the repository default branch.

### Repository Tree

To print a file tree for the project, just use the `repo tree` command along with
the repo name as the SSH command to your Soft Serve Plus server:

```sh
ssh -p 23231 localhost repo tree soft-serve-plus
```

You can also specify the sub-path and a specific reference or branch.

```sh
ssh -p 23231 localhost repo tree soft-serve-plus server/config
ssh -p 23231 localhost repo tree soft-serve-plus main server/config
```

From there, you can print individual files using the `repo blob` command:

```sh
ssh -p 23231 localhost repo blob soft-serve-plus cmd/soft/main.go
```

You can add the `-c` flag to enable syntax coloring and `-l` to print line
numbers:

```sh
ssh -p 23231 localhost repo blob soft-serve-plus cmd/soft/main.go -c -l

```

Binary files are not printed unless you add `--raw`. Output is stripped of
escape sequences and control characters and ends with a newline, whether or
not the SSH session has a terminal: the server cannot tell whether the
client's stdout is one (`ssh host repo blob ...` allocates no terminal, yet
prints on yours). Add `--raw` to get the exact bytes, with no newline added and
no size limit. `repo commit --patch` is treated the same way: add `--raw` for
a patch to pipe into `git apply`.

Upgrading: a script that pipes `repo blob` or `repo commit --patch` output
into a file or `git apply` must now pass `--raw`; without it the output is
sanitised and a file's escape sequences and control characters are lost.

### Repository webhooks

Soft Serve Plus supports repository webhooks using the `repo webhook` command. You
can create and manage webhooks for different repository events such as _push_,
_collaborator_, and _branch_tag_create_ events.

```
Manage repository webhooks

Usage:
  ssh -p 23231 localhost repo webhook [command]

Aliases:
  webhook, webhooks

Available Commands:
  create      Create a repository webhook
  delete      Delete a repository webhook
  deliveries  Manage webhook deliveries
  list        List repository webhooks
  update      Update a repository webhook

Flags:
  -h, --help[=true|false]   help for webhook
```

Every attempt to send an event is recorded as a delivery, which `repo webhook
deliveries` lists and can redeliver. Each webhook keeps its 100 most recent
deliveries: recording one deletes the older ones. While deliveries are being
recorded concurrently, or if a cleanup fails, a webhook can briefly hold a few
more until its next delivery is recorded. Upgrading trims existing deliveries
to the same limit. The trim frees space inside the database but does not shrink
its files. On SQLite, stop the server and run `sqlite3 <database file> VACUUM`
to shrink the file; VACUUM writes a full copy, so it needs free disk space up
to about the size of the file. On Postgres, autovacuum makes the space
reusable, and `VACUUM FULL webhook_deliveries` returns it to the system.

A repository can have at most 20 webhooks.

An event whose request fails with a connection error, a 5xx status or a 429
status is sent again, at most twice more, 1 and 2 seconds later, and only while that is within
10 seconds of the first attempt: a receiver that does not answer is not retried
after its timeout. Each attempt is its own delivery, and they all carry the
same `X-SoftServe-Delivery` GUID. Nothing else is retried: not another 4xx,
not a request that got a 2xx status even if its response then broke, not an
address the server refuses to connect to, an invalid URL, or a TLS certificate
that does not verify, and not a redelivery.

The server sends every event in the background, push and branch/tag events
included: a push does not wait for the receivers. A push's events are sent
after the push has finished, one push at a time per repository and in order,
behind the repository's other events. Each pushed ref sends its branch/tag
event and its push event, if a webhook subscribes to them. The `sender` and
`pusher` are the account that pushed, as it was signed in; they are empty for
an anonymous push or a key with no account. When too many events are waiting,
a push's events are dropped and recorded as undelivered, so they can be
redelivered. They are recorded in the background, one push at a time and for
at most 30 seconds each, so a push does not wait for it; if that backlog is
itself full, the dropped events are only logged.

One owner's repositories use at most 8 of the 32 background senders at once, so
a user whose receivers stall cannot hold up other users' events. One push
sends at most 100 events and for at most 5 minutes; the rest of its events are
recorded as undelivered, so they can be redelivered.

A push event lists at most the 20 newest pushed commits. To keep its payload
small, a commit message is cut to 4 KiB (ending in `[message truncated by Soft
Serve]`), a title to 1 KiB and an author or committer name or email to 256
bytes, and older commits are left out once the listed commits hold about 64 KiB
of text. The newest commit is always listed.

#### Delivery headers and signatures

Every webhook request carries these headers:

- `X-SoftServe-Event`: the event, such as `push` or `repository`.
- `X-SoftServe-Delivery`: a GUID for the event. A redelivery sends the GUID
  of the delivery it repeats, so a receiver can skip an event it has already
  handled.
- `X-SoftServe-Timestamp`: when the request was signed, in seconds since the
  Unix epoch. A redelivery gets a new timestamp.

A webhook with a secret also signs each request with HMAC-SHA256, keyed with
the secret:

- `X-SoftServe-Signature-V2`: `sha256=` and the hex HMAC of the timestamp, a
  `.`, the delivery GUID, a `.` and the request body. Check this one, reject
  timestamps too far from your clock (five minutes, say) and remember the
  GUIDs seen within that window to refuse replayed requests.
- `X-SoftServe-Signature`: `sha256=` and the hex HMAC of the body alone. It
  is kept for existing receivers; it does not stop a captured request from
  being replayed.

Compare signatures in constant time, for example with `hmac.Equal` in Go.

Repository events for a rename or a default branch change carry the old
value in `changes`, as `changes.name.from` or `changes.default_branch.from`.
Push events say whether the push was `forced` (the ref moved to a commit that
does not contain its old one) and who the `pusher` was; a push that creates a
branch or tag lists only the commits no other branch or tag already had.

#### Webhooks to internal services

Webhooks are protected against server-side request forgery: by default a
webhook URL may not point at loopback, a private network, a link-local or
cloud metadata address, or any other internal address. This is checked when a
webhook is created or updated, and again when each delivery connects, so a
name that later resolves to an internal address is refused too. Redirects are
never followed.

To send webhooks to an internal service such as a CI server, list it in
`webhook.allowed_hosts` (or `SOFT_SERVE_WEBHOOK_ALLOWED_HOSTS`, comma
separated):

```yaml
webhook:
  allowed_hosts:
    - "jenkins.internal.example" # this name, on any port
    - "10.20.0.0/16"             # any URL whose addresses fall in this range
    - "127.0.0.1:8080"           # only port 8080 on loopback
```

The entries are trusted differently:

- An IP address or CIDR range allows the addresses it covers whatever host
  name the URL uses. It is checked against the address actually connected to,
  so DNS cannot get around it. Prefer it when the service has a fixed address.
- A hostname allows that name to resolve to loopback, RFC1918, CGNAT
  (100.64.0.0/10) and IPv6 unique local (fc00::/7) addresses. The name is
  resolved again for every delivery, so whoever controls its DNS decides
  which of those addresses is reached; list only names you trust. A hostname
  entry never opens anything else, and it does not cover other names that
  resolve to the same addresses. `localhost` names need a hostname entry.
- Link-local addresses, including the 169.254.169.254 metadata service, the
  other cloud metadata addresses (`fd00:ec2::254`, `fd00:ec2::23`,
  `fd20:ce::254`, `fd00:c1::a9fe:a9fe`, `100.100.100.200`) and the
  remaining reserved ranges can only be opened by an IP or CIDR entry inside
  that range, such as `169.254.169.254`; a broad entry such as `0.0.0.0/0`
  does not open them.
- An entry in an IPv6 transition range, such as NAT64 (`64:ff9b::/96`) or
  6to4 (`2002::/16`), also reaches the IPv4 addresses embedded in the
  addresses it covers once a gateway translates them, metadata addresses
  included: `64:ff9b::/96` reaches 169.254.169.254 as `64:ff9b::a9fe:a9fe`.
  List such ranges only if you mean every IPv4 address behind them.

When a webhook is created or updated, every address its name resolves to must
be public or allowed, otherwise the webhook is refused. At delivery, addresses
that are neither are skipped and only the others are connected to; if none is
left, the delivery fails. Existing webhooks follow the list in effect when they are
delivered: removing an entry stops deliveries to it, which are then recorded as
failed. The list applies to webhooks only. Git LFS transfers and HTTP repository
imports and mirrors are not affected by it.

## The Soft Serve Plus TUI

Soft Serve Plus TUI is mainly used to browse repos over SSH. You can also use it to
browse local repositories with `soft browse` or running `soft` within a Git
repository.

```sh
ssh localhost -p 23231
```

It's also possible to “link” to a specific repo:

```sh
ssh -p 23231 localhost -t soft-serve-plus
```

The TUI's About tab shows the `README.md` of the `.soft-serve` repository.
Only a server admin can create that repository or rename one to it, and the
About tab shows its README only while a server admin owns it, and only to
users who can read it: make it private to show it to collaborators only. A
`.soft-serve` that an anonymous user created (possible before the name was
reserved, with `anon-access` set to `read-write`) is not shown; delete it and
create it again as an admin.

You can copy text to your clipboard over SSH. For instance, you can press
<kbd>c</kbd> on the highlighted repo in the menu to copy the clone command
[^osc52].

[^osc52]:
    Copying over SSH depends on your terminal support of OSC52. Refer to
    [go-osc52](https://github.com/aymanbagabas/go-osc52) for more information.

## Hooks

Soft Serve Plus supports git server-side hooks `pre-receive`, `update`,
`post-update`, and `post-receive`. This means you can define your own hooks to
run on repository push events. Hooks can be defined as a per-repository hook,
and/or global hooks that run for all repositories.

Per-repository hooks live in the repository's `hooks` directory,
`<data path>/repos/<repo>.git/hooks`. Soft Serve Plus owns the
`hooks/<name>` scripts there and writes them again when the repository is
created and on `soft admin sync-hooks` or `soft serve --sync-hooks`, so do not
edit them. Each one runs every executable file in `hooks/<name>.d/`, so put
your own per-repository hooks there, for example
`hooks/post-receive.d/notify`.

Global hooks live in `<data path>/hooks` (`SOFT_SERVE_DATA_PATH`) and run for
every repository. Defining global hooks is useful if you want to run CI/CD for
example. Global hooks run only when they are executable. Windows has no execute
bit, so there every global hook file is run with `sh`, the one that comes with
Git for Windows, the way git runs its own hooks.

"Executable" means executable by the user the server runs as, as `test -x`
sees it: a hook that only other users may execute is skipped, as git skips
such a hook. An executable hook without a `#!` line is run with `sh`. (Before
the generated scripts ran global hooks themselves, `soft hook` ran a hook with
any execute bit set, and one it could not execute, or one without a `#!` line,
failed and refused the push.)

The generated scripts run the global hook themselves and start no `soft`
process, so a push of many refs costs a shell per ref, not a program that opens
the database. The server does the rest itself once the push has finished: it
sends the push's webhooks and updates the repository's last-modified time.
Repositories whose hooks were written by an older version keep calling
`soft hook` until you run `soft admin sync-hooks` (or start the server once
with `--sync-hooks`); they keep working meanwhile.

`soft repo branch delete` and `soft repo tag delete` run the repository's
`pre-receive` and `update` hooks, and so the hooks in `hooks/update.d/` and the
global `update` and `pre-receive` hooks, for the deleted ref, as a push that
deletes it would, with the environment of a push's hooks. A hook that exits
non-zero refuses the delete and its output is shown to the client. The ref is
deleted only if it still holds the ID the hooks were given: when a push moved
it meanwhile, the command fails with an error and deletes nothing. After a
successful delete they run the `post-receive` and `post-update` hooks, whose
exit status and output, as for a push, change nothing (a failure is logged).
Unlike for a push, `SOFT_SERVE_PUSH_REFS` is not set for them, because the
command sends the webhook event itself and a push's would send it twice. A
hook that exits but leaves a background process holding its output does not
hold the command up beyond a few seconds.

Hooks run only for a push and those two commands, over SSH or HTTP. Besides what git sets (such as
`GIT_DIR` and `GIT_PUSH_OPTION_*`), they get:

- `SOFT_SERVE_REPO_NAME`: the repository's name;
- `SOFT_SERVE_REPO_PATH`: its directory;
- `SOFT_SERVE_USERNAME`: the account that pushed, unset for an anonymous push;
- `SOFT_SERVE_PUBLIC_KEY`: over SSH, the key the pusher signed in with (empty
  for a keyless session);
- `SOFT_SERVE_DATA_PATH`, `SOFT_SERVE_CONFIG_LOCATION` and the server's other
  settings as `SOFT_SERVE_*` variables (see [Server Configuration](#server-configuration)),
  except the database data source, `SOFT_SERVE_DB_DATA_SOURCE`, which may hold
  a password;
- `SOFT_SERVE_PUSH_REFS`: a file under `<data path>/tmp` that the server reads
  to learn which refs the push updated; the generated `post-receive` script
  writes to it. The server removes it after the push, and any left by a
  server that stopped mid-push when it next starts;
- `SOFT_SERVE_HOOK_CONFIG`: `<data path>/hook-config.yaml`, the settings of the
  running server that `soft hook` (run by hooks from older versions) uses: its
  log format and time format, with `<data path>/log/hooks.log` as the log
  file. It holds nothing else, no database data source, keys or key paths.
  The server writes it when it starts, and `soft hook` reads it instead of
  `config.yaml`, so an edit to `config.yaml` reaches hooks only when the
  server restarts, and a mistake in it does not break pushes meanwhile. If
  `soft hook` cannot load it, the push fails with `internal server error`
  and the reason goes to `<data path>/log/hooks.log`. The file is created
  with mode 0600; on Windows that mode means nothing, and the file has the
  access the data directory's ACLs give it.

No other git command the server runs, such as a fetch or a clone over any of
SSH, HTTP or `git://`, gets these variables.

Here's an example of sending a message after receiving a push event. The
server writes it to `<data path>/hooks/update.sample` when it creates the
global hooks directory; rename it to `<data path>/hooks/update` and make it
executable to try it:

```sh
#!/bin/sh
#
# An example hook script to echo information about the push
# and send it to the client.
#
# To enable this hook, rename this file to "update" and make it executable.

refname="$1"
oldrev="$2"
newrev="$3"

# Safety check
if [ -z "$GIT_DIR" ]; then
        echo "Don't run this script from the command line." >&2
        echo " (if you want, you could supply GIT_DIR then run" >&2
        echo "  $0 <ref> <oldrev> <newrev>)" >&2
        exit 1
fi

if [ -z "$refname" -o -z "$oldrev" -o -z "$newrev" ]; then
        echo "usage: $0 <ref> <oldrev> <newrev>" >&2
        exit 1
fi

# Check types
# if $newrev is 0000...0000, it's a commit to delete a ref.
zero=$(git hash-object --stdin </dev/null | tr '[0-9a-f]' '0')
if [ "$newrev" = "$zero" ]; then
        newrev_type=delete
else
        newrev_type=$(git cat-file -t $newrev)
fi

echo "Hi from Soft Serve Plus update hook!"
echo
echo "Repository: $SOFT_SERVE_REPO_NAME"
echo "RefName: $refname"
echo "Change Type: $newrev_type"
echo "Old SHA1: $oldrev"
echo "New SHA1: $newrev"

exit 0
```

Now, you should get a message after pushing changes to any repository.

## A note about RSA keys

RSA keys work: by default the server accepts RSA signatures made with SHA-2
(`rsa-sha2-256` and `rsa-sha2-512`), which OpenSSH 7.2 and later use. It
refuses the SHA-1 `ssh-rsa` signatures of older clients unless `ssh-rsa` is
appended to `ssh.public_key_auth_algorithms` (see
[SSH Algorithms](#ssh-algorithms)). Ed25519 keys are still the better choice
for new keys. Not sure what type of keys you have? You can check with the
following:

```sh
$ find ~/.ssh/id_*.pub -exec ssh-keygen -l -f {} \;
```

## Contributing

See [contributing][contribute].

[contribute]: https://github.com/VitaliiLazebnyi/soft-serve-plus/pulls

## Feedback

Found a bug or have an idea? Please open a [pull request](https://github.com/VitaliiLazebnyi/soft-serve-plus/pulls).

## License

[MIT](https://github.com/VitaliiLazebnyi/soft-serve-plus/raw/main/LICENSE)

---

Based on [Soft Serve](https://github.com/charmbracelet/soft-serve) by [Charm](https://charm.sh). Thank you to
everyone who built and contributed to the original project.
