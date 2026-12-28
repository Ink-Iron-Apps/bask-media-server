# Watching away from home

At home, a device finds BMS by its address on the network and nothing here is
needed. Away from home, something has to carry the connection to the machine
BMS runs on. Try [a direct connection](#a-direct-connection) first. The rest of
this page is for when that cannot work, because the router is not yours, or the
internet provider shares one address between many homes, or you would rather
not have a port open. In each of those the home machine makes an outgoing
connection, which almost every network allows.

| | Viewers install something | Costs money | Good for |
|---|---|---|---|
| [A direct connection](#a-direct-connection) | No | No | Sharing with people in other homes, at full speed |
| [Tailscale](#tailscale) | Yes, on every device | No, for a household | Most people |
| [Tailscale with your own relay](#tailscale-with-your-own-relay) | Yes, on every device | A small rented server | Tailscale works but is slow |
| [Tailscale Funnel](#tailscale-funnel) | No | No | Sharing with people in other homes |
| [Your own public relay](#your-own-public-relay) | No | A small rented server and a domain name | Televisions, relatives, borrowed devices |

## A direct connection

BMS can do the whole of this itself. It needs a server claimed with a
[Bask account](CLOUD-ACCOUNTS.md) and a router with UPnP turned on, which many
have.

In the BMS admin page, under Settings, find "Bask account" and tick "Let people
connect straight to this server from the internet". BMS then:

1. asks the account service for a name that points at your home's address;
2. gets a certificate for that name from Let's Encrypt, so the connection is
   encrypted from end to end;
3. asks the router to let one port through, a random one that is the same from
   then on;
4. has the account service try it from outside, and gives the address to the
   people you invited only if that worked.

It checks every ten minutes, so a new address from your internet provider is
followed by itself. Films go straight from your machine to theirs.

**This makes BMS reachable from the internet.** The admin page is not served
there, and nobody gets in without an account you allowed, but the server can be
seen. The name it gets is made of random letters, and certificates are public
records, so do not think of the name as a secret.

If it says it is not reachable:

- **No router answered.** Turn on UPnP in the router's settings, or forward the
  port BMS names to this machine by hand. BMS notices either.
- **The router opened the port and nothing got through.** A firewall on this
  machine is the usual reason. On Windows, as an administrator:

  ```
  netsh advfirewall firewall add rule name="Bask Media Server" dir=in action=allow program="C:\path\to\bms.exe" enable=yes
  ```

- **There is a second router.** The box from the internet provider is often a
  router as well, with yours plugged into it. In its settings, turn on bridge
  mode, or set its DMZ to the address BMS names, which is your own router.
- **The provider shares one address between several households.** No setting at
  home can change that. Use [Funnel](#tailscale-funnel) or
  [your own relay](#your-own-public-relay).

An address from one of the sections below can be published as well. Bask tries
the direct one first and falls back to the others.

## Tailscale

[Tailscale](https://tailscale.com/download) joins your own devices into a
private network, wherever they are. Nothing is visible to anybody else.

1. Install it on the machine running BMS and sign in.
2. On that machine, share BMS with your other devices:

   ```
   tailscale serve --bg --https=32500 http://127.0.0.1:32500
   ```

   It prints the address, such as `https://media.tail1234.ts.net:32500`. The
   first time, it may ask you to turn on HTTPS for your network.
3. Install Tailscale on the phone, tablet or television and sign in to the same
   account.
4. In Bask, add the server with that address and a token from the BMS admin
   page.

Tailscale connects two devices directly when it can. When it cannot, it goes
through a shared relay of its own, which is free and can be too slow for video.
`tailscale status` on either machine shows `direct` or `relay` beside the other
one while something is playing. If it stays on `relay` and playback stutters,
use the next section.

## Tailscale Funnel

[Funnel](https://tailscale.com/docs/features/tailscale-funnel) gives BMS an
address anybody can open, with nothing to install on their side and no port
opened at home. This is the one to use with
[invitations](CLOUD-ACCOUNTS.md). It makes BMS reachable from the internet:
nobody gets in without an account or a token, but the sign-in page can be seen.

1. Give BMS a second address that has no admin page, by adding this to its
   settings file and restarting it:

   ```
   public-addr = 127.0.0.1:32501
   ```

2. On the same machine, as an administrator, point Funnel at that address and
   not at the usual one:

   ```
   tailscale funnel --bg --https=8443 http://127.0.0.1:32501
   ```

   Funnel can use ports 443, 8443 and 10000 only. The first time, it asks you
   to allow Funnel for your network.
3. In the BMS admin page, under Settings, publish the address it printed, such
   as `https://media.tail1234.ts.net:8443`.

Everything goes through Tailscale's servers, which cannot read it. They limit
the speed and do not say to what, so try a film before you invite anybody.
`tailscale funnel --https=8443 off` closes it again.

## Tailscale with your own relay

This keeps everything above and gives Tailscale a faster relay to use: a small
rented server with a public address. See
[choosing a server](#choosing-a-server).

1. Install Tailscale on the rented server and sign in to the same account.
2. Open one UDP port in its firewall, and tell Tailscale to relay on it:

   ```
   sudo tailscale set --relay-server-port=40000
   ```

3. In the Tailscale admin console, under Access controls, let your devices use
   it. Give the rented server the tag `tag:relay` there, and add this to the
   policy file beside what is already in it:

   ```json
   "tagOwners": { "tag:relay": ["autogroup:admin"] },
   "grants": [
     {
       "src": ["autogroup:member"],
       "dst": ["tag:relay"],
       "app": { "tailscale.com/cap/relay": [] }
     }
   ]
   ```

   `src` has to cover the machine BMS runs on. If that machine has a tag of its
   own, add the tag to the list.

Tailscale uses it by itself when a direct connection fails; Bask's address for
the server does not change. Its own page is
[Tailscale Peer Relays](https://tailscale.com/docs/features/peer-relay).

## Your own public relay

Viewers get an ordinary web address, such as `https://media.example.com`, and
install nothing but Bask. The rented server receives the connection and passes
it down a tunnel the home machine opened.

```
Bask ── https ──► rented server (Caddy, frps) ◄── tunnel ── home machine (frpc, BMS)
```

**This puts BMS on the public internet.** Every library request still needs a
token, and the setup below keeps the admin page off the public address. Keep
BMS and the rented server up to date, and give each person their own account
rather than an administrator's token.

You need a [rented server](#choosing-a-server), and a domain name whose DNS
record for `media.example.com` points at it. The tunnel is
[frp](https://github.com/fatedier/frp/releases), which has a build for Linux,
Windows and macOS. Use the same version of it at both ends.

### On the rented server

Open ports 80, 443 and 7000 (TCP) in its firewall, and nothing else for this.

Unpack frp into `/opt/frp`. In that folder, make a certificate so the home
machine can tell your relay from an impostor, and a password for the tunnel:

```
openssl req -x509 -newkey ed25519 -nodes -days 3650 \
  -keyout relay.key -out relay.crt \
  -subj /CN=bask-relay -addext subjectAltName=DNS:bask-relay
openssl rand -hex 32
```

`/opt/frp/frps.toml`, with that password in it:

```toml
bindPort = 7000
proxyBindAddr = "127.0.0.1"
allowPorts = [{ single = 32500 }]

auth.token = "the password"

transport.tls.force = true
transport.tls.certFile = "/opt/frp/relay.crt"
transport.tls.keyFile = "/opt/frp/relay.key"
```

`proxyBindAddr` matters: without it, BMS is also reachable on port 32500
directly, with no HTTPS.

Start it at boot with `/etc/systemd/system/frps.service`, then
`sudo systemctl enable --now frps`:

```ini
[Unit]
Description=Tunnel for Bask Media Server
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/opt/frp/frps -c /opt/frp/frps.toml
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

Install [Caddy](https://caddyserver.com/docs/install), which gets and renews
the HTTPS certificate by itself. In `/etc/caddy/Caddyfile`, then
`sudo systemctl reload caddy`:

```
media.example.com {
	@admin path /admin /admin/*
	respond @admin 404
	reverse_proxy 127.0.0.1:32500
}
```

The admin page still works at home, at the address it always had.

### On the home machine

Unpack frp and copy `relay.crt` from the rented server beside it. Leave
`relay.key` where it is; it never leaves the relay. `frpc.toml`:

```toml
serverAddr = "media.example.com"
serverPort = 7000
loginFailExit = false

auth.token = "the password"

transport.tls.trustedCaFile = "relay.crt"
transport.tls.serverName = "bask-relay"

[[proxies]]
name = "bask-media-server"
type = "tcp"
localIP = "127.0.0.1"
localPort = 32500
remotePort = 32500
```

Run it from that folder:

```
frpc -c frpc.toml
```

It should say `start proxy success`. Once it works, have it start with the
machine: a systemd service like the one above on Linux, or a task in Task
Scheduler on Windows that runs at startup, with the folder in "Start in".

BMS can stay on `127.0.0.1:32500`. Nothing on the home network has to reach it
for this to work.

### Checking it

From a phone with Wi-Fi off:

- `https://media.example.com/identity` answers.
- `https://media.example.com/admin/` says 404.
- `http://media.example.com:32500/identity` does not answer.

Then add `https://media.example.com` in Bask with a token.

## Choosing a server

The smallest one a provider sells is enough, because it only passes data
along. What matters:

- **Where it is.** Everything goes there and back, so pick somewhere between
  home and where you watch.
- **How much data is included.** An hour of video at 8 Mbps is about 3.6 GB,
  and at 20 Mbps about 9 GB. Thirty hours a month at 8 Mbps is about 110 GB.
  Some providers count it in both directions, which doubles that.
- **The upload speed at home.** A relay cannot make this faster. If home
  uploads at 10 Mbps, that is the most that can be watched away from it, and
  each account's streaming limit in BMS can be set to fit.

## Cloudflare Tunnel

It also needs no open port, and works for the pages and the posters. It is not
a relay for video:
[Cloudflare's terms](https://www.cloudflare.com/service-specific-terms-application-services/)
do not allow video through the free, Pro or Business network without their paid
video products, and they can limit an account that does it.
