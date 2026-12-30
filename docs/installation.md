# Installation

You need a Linux server that reaches your routers over SSH, and Go 1.27 or later to build. The server that runs the program does not need Go.

## 1. Configure

```bash
git clone https://github.com/paolokappa/goline-looking-glass.git
cd goline-looking-glass
make setup
```

Write your network and your routers in `config.json`: the [README](../README.md#configuration) explains the keys, the [router guide](router-config.md) shows how to create the user on the router. This file holds passwords: never commit it.

## 2. Collect the keys of the routers

The program connects only to routers whose SSH key it knows. Use the same names that you wrote in `connection.host`:

```bash
ssh-keyscan router1.example.net router2.example.net > known_hosts
ssh-keygen -lf known_hosts
```

For a port other than 22 add `-p`: `ssh-keyscan -p 2222 router1.example.net`. Keep all the lines of a router, one for each type of key.

`ssh-keyscan` believes whoever answers, so check once that the fingerprints are really those of your routers. Read them from a console or from a session that you already trust. On Junos:

```
start shell command "ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub"
```

On VRP `display rsa local-key-pair public` and `display ecc local-key-pair public` show the public keys. If they do not match, stop: something is between you and the router.

When you change the key of a router, collect it again and restart the program.

## 3. Build and install

```bash
make build
make data        # optional: names and exchanges from PeeringDB
sudo useradd -r -s /usr/sbin/nologin looking-glass
sudo mkdir -p /opt/looking-glass/logs /opt/looking-glass/data
sudo cp -r build/looking-glass index.html public known_hosts tools /opt/looking-glass/
sudo cp data/*.json /opt/looking-glass/data/      # if you ran make data
sudo install -o looking-glass -m 400 config.json /opt/looking-glass/config.json
sudo chown looking-glass /opt/looking-glass/logs
```

To write the queries in a file too, set `logFile` to `/opt/looking-glass/logs/lg.log`. Then create `/etc/systemd/system/looking-glass.service`:

```ini
[Unit]
Description=GOLINE Looking Glass
After=network-online.target
Wants=network-online.target

[Service]
User=looking-glass
WorkingDirectory=/opt/looking-glass
ExecStart=/opt/looking-glass/looking-glass
Environment=GIN_MODE=release
Restart=on-failure
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=/opt/looking-glass/logs
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now looking-glass
curl http://127.0.0.1:3002/api/health
```

## 4. Put a web server in front

The program speaks plain HTTP and listens on this machine only. Publish it with HTTPS from the same machine: the program believes the address of the visitor only when it comes from `127.0.0.1` or `::1`.

Apache (`a2enmod proxy proxy_http ssl`):

```apache
<VirtualHost *:443>
    ServerName lg.example.net
    SSLEngine on
    SSLCertificateFile    /etc/ssl/certs/lg.example.net.pem
    SSLCertificateKeyFile /etc/ssl/private/lg.example.net.key

    ProxyPass        / http://127.0.0.1:3002/ flushpackets=on timeout=600
    ProxyPassReverse / http://127.0.0.1:3002/
</VirtualHost>
```

Nginx, inside the `server` block:

```nginx
location / {
    proxy_pass http://127.0.0.1:3002;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_buffering off;
    proxy_read_timeout 600s;
}
```

`flushpackets=on` and `proxy_buffering off` send each hop to the browser as soon as the router writes it.

HTTPS is not optional: the pass of the human check is a `Secure` cookie, and at most `localhost` gets it over plain HTTP.

## 5. Keep names and exchanges fresh

Once a week is enough. In `/etc/cron.d/looking-glass`:

```
17 4 * * 1  root  cd /opt/looking-glass && python3 tools/peeringdb.py data
```

The program reads the new files within an hour, without a restart. The same is true for the MaxMind databases set in `geoCity` and `geoASN`.

## Make it yours

Colours are at the top of `index.html`. The icon of the browser tab is `public/images/favicon.ico`. The page is read when the program starts, so restart it after a change.

## If something does not work

| What you see | Where to look |
|---|---|
| `Failed to load configuration` | The message names the key. `config.json` is read from the directory where the program starts |
| `Failed to load the router keys` | `known_hosts` is missing: see step 2 |
| `the router is not available right now` | The journal has the reason. `key is unknown` or `key mismatch`: see step 2. Otherwise try `ssh user@router` from the server: password, or the filter on the router |
| The human check never ends | The page is open over plain HTTP and not on `localhost`: use HTTPS |
| Everybody shares the same limit | The web server in front does not send `X-Forwarded-For`, or is on another machine |
| The answer arrives all at the end | The web server in front keeps it: see step 4 |

Questions: [noc@goline.ch](mailto:noc@goline.ch)
