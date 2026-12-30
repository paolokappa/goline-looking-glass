<p align="center">
  <a href="https://lg.goline.ch"><img src="docs/images/banner.jpg" alt="GOLINE IT Services, Looking Glass: BGP routes, ping and traceroute from your routers, on the web" width="100%"></a>
</p>

<p align="center">
  <a href="CHANGELOG.md"><img src="https://img.shields.io/badge/version-3.3.1-7fe0a8" alt="Version 3.3.1"></a>
  <a href="https://go.dev"><img src="https://img.shields.io/badge/Go-1.27+-2bc4e6?logo=go&logoColor=white" alt="Go 1.27 or later"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-8f6bff" alt="MIT license"></a>
  <a href="https://github.com/paolokappa/goline-looking-glass/actions/workflows/ci.yml"><img src="https://github.com/paolokappa/goline-looking-glass/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://www.peeringdb.com/asn/202032"><img src="https://img.shields.io/badge/AS-202032-ffc451" alt="AS202032"></a>
</p>

<p align="center">
  <a href="https://lg.goline.ch"><b>Live site</b></a> &nbsp;·&nbsp;
  <a href="#quick-start">Quick start</a> &nbsp;·&nbsp;
  <a href="#configuration">Configuration</a> &nbsp;·&nbsp;
  <a href="#api">API</a> &nbsp;·&nbsp;
  <a href="#security">Security</a> &nbsp;·&nbsp;
  <a href="CHANGELOG.md">Changelog</a>
</p>

A looking glass lets anyone see the Internet from inside your network: which route you use to reach an address, how far it is, and which networks are on the way. This one asks your Juniper and Huawei routers over SSH and draws the answer while it arrives.

It is one Go program and one page. No database, no outside service, nothing loaded from other sites.

It is the work of [GOLINE SA](https://www.goline.ch), a Swiss network and IT services provider, which runs it at [lg.goline.ch](https://lg.goline.ch).

## See it at work

<p align="center"><img src="docs/images/home.jpg" alt="Home page: six queries, address, protocol and router, above the Earth seen from space" width="100%"></p>

**Traceroute on the map.** Two routers asked together, two routes drawn hop by hop.

<p align="center"><img src="docs/images/traceroute.jpg" alt="Traceroute from two routers to Tokyo: one route goes through New York and Los Angeles, the other through Mumbai and Singapore" width="88%"></p>

**A BGP route as a constellation.** Each star is a network. The lit line is the path in use.

<p align="center"><img src="docs/images/bgp-route.jpg" alt="Eight paths to a prefix, with the best one lit" width="88%"></p>

<table>
  <tr>
    <td width="67%"><img src="docs/images/bgp-sessions.jpg" alt="BGP sessions with uptime and routes received"></td>
    <td width="33%"><img src="docs/images/human-check.jpg" alt="Human check: put the piece in its place"></td>
  </tr>
  <tr>
    <td align="center"><b>BGP sessions</b> with uptime and routes received</td>
    <td align="center"><b>Human check</b> with no outside service</td>
  </tr>
</table>

<table>
  <tr>
    <td width="33%"><img src="docs/images/mobile-home.jpg" alt="Home page on a phone"></td>
    <td width="33%"><img src="docs/images/mobile-map.jpg" alt="Traceroute map on a phone"></td>
    <td width="33%"><img src="docs/images/mobile-traceroute.jpg" alt="Traceroute hops on a phone"></td>
  </tr>
  <tr>
    <td align="center" colspan="3"><b>On the phone</b>, with nothing left out</td>
  </tr>
</table>

<p align="center"><sub>Networks, addresses and names in the pictures are examples.</sub></p>

## What it can ask

| Query | Juniper (Junos) | Huawei (VRP) |
|---|---|---|
| Traceroute | `traceroute … wait 2` | `tracert -w 2000 …` |
| Ping | `ping count 5` | `ping` |
| BGP route | `show route table inet.0` | `display bgp routing-table` |
| BGP summary | `show bgp summary` | `display bgp peer` |
| BGP neighbors | `show bgp neighbor` | `display bgp peer verbose` |
| Advertised routes | `show route advertising-protocol bgp` | `display bgp routing-table peer … advertised-routes` |

All of them work with IPv4 and IPv6. Every map can be saved as a picture or shared as a link.

## Quick start

You need Go 1.27 or later and a router that accepts SSH.

```bash
git clone https://github.com/paolokappa/goline-looking-glass.git
cd goline-looking-glass
make setup                                      # creates config.json from the example
```

Write your network and your routers in `config.json`. Then collect the keys of the routers, build and start:

```bash
ssh-keyscan router1.example.net router2.example.net > known_hosts
ssh-keygen -lf known_hosts                      # compare these with the keys on the routers
make build
./build/looking-glass
```

Open <http://localhost:3002>.

Two more steps make it better:

- `make data` fetches from PeeringDB the names of the networks and the places of the exchanges. Without it the page works and shows numbers only.
- On a public server put Apache or Nginx in front, with HTTPS. The [installation guide](docs/installation.md) has everything, from the systemd unit to the web server.

## Configuration

Everything is in `config.json`, in the directory where the program starts. [config.example.json](config.example.json) is complete.

**Your network**, `site`. The page is written with these values, so letters, digits, spaces and `. , ( ) + / ’ _ -` are all a name can have.

| Key | Meaning |
|---|---|
| `asn` | Your AS number, digits only |
| `name`, `city`, `country` | Who you are and where the routers are |
| `lat`, `lon` | Position of the routers in degrees. The maps start here, and distances are measured from here |
| `url`, `contact` | Your website and the mail address of who runs the network |
| `domain`, `exchanges` | Optional. With `"domain": "example.net"` and `"exchanges": {"ix-one": "Example IX"}`, a router of yours named `core1.ix-one.example.net` is shown at Example IX |

**Each router**, in `routers`.

| Key | Meaning |
|---|---|
| `name` | Short name used in links and in the API |
| `title` | Name on the page. What follows ` - ` is not shown on the button |
| `osType` | `junos` or `huawei` |
| `location`, `ipv4Enabled`, `ipv6Enabled` | Given by `/api/routers`, for who uses the API |
| `connection` | `host`, `port` (22), `username`, `password`. Those in the example are placeholders: choose your own |

**The rest** can stay as it is.

| Key | Default | Meaning |
|---|---|---|
| `listen` | `127.0.0.1:3002` | Where the program listens. The variable `LG_LISTEN` wins |
| `knownHosts` | `known_hosts` | SSH keys of the routers. The variable `LG_KNOWN_HOSTS` wins |
| `dataDir` | `data` | Files made by `make data` |
| `geoCity`, `geoASN` | none | Paths of the MaxMind City and ASN databases (`.mmdb`), GeoLite2 or GeoIP2 |
| `hiddenPeers` | none | Addresses of BGP neighbors that visitors do not see, such as a route monitor |
| `logFile` | none | File where each query is written, besides the journal |
| `security.rateLimit` | 100 in 900000 ms | Requests (`max`) from one visitor in a window (`windowMs`) |
| `security.allowedOrigins` | none | Other sites whose pages may call the API |

The data files and the databases are read again within an hour when they change. The rest needs a restart.

The user on the router needs a few read commands only: the [router guide](docs/router-config.md) shows how to create it.

## API

| Method | Path | What it does |
|---|---|---|
| `GET` | `/api/health` | State and version |
| `GET` | `/api/routers` | Routers you can ask |
| `GET` | `/api/human` | A new puzzle |
| `POST` | `/api/human` | Checks the answer and gives a pass, in a cookie: 25 queries in 30 minutes |
| `GET` | `/api/pass` | Queries left on the pass |
| `GET` | `/api/challenge` | The small proof of work that goes with each query |
| `POST` | `/api/execute` | Runs a query and answers at the end |
| `POST` | `/api/execute-stream` | Runs a query and sends each piece as it arrives |

A query needs the pass and a solved challenge: a `nonce` for which the SHA-256 of `challenge:nonce`, in hex, starts with as many zeros as `difficulty` says.

```json
{"query": "trace", "protocol": "IPv4", "addr": "8.8.8.8", "router": "router1",
 "challenge": "…", "nonce": "48213", "hash": "0000…"}
```

`query` is one of `trace`, `ping`, `bgp`, `summary`, `unicast neighbors`, `advertised-routes`. The stream has one JSON object on each line, with a `type`: `start`, `item` (a hop or a ping reply), `data` (a line of the router), `result` (the whole answer, read), then `complete` or `error`. Empty lines only keep the connection alive.

## Security

- **No text from a visitor reaches a router.** The address is read, checked and written again by the program; anything else is refused. Only public addresses can be probed.
- **Router keys are verified.** A router that is not in `known_hosts`, or whose key changed, is not used.
- **Limits everywhere:** requests for each visitor, four sessions on each router, two minutes and 4 MB for each answer.
- **BGP neighbors without their secrets.** Only state, counters and your descriptions are shown, never policies or authentication.
- **Never publish `config.json`.** It holds the passwords of your routers. Git ignores it here: keep it that way.
- **Give the router user the least it needs**, and accept its SSH only from the server of the looking glass.
- **Found a problem?** Write to [noc@goline.ch](mailto:noc@goline.ch) before opening a public issue.

## How it is made

| File | What it does |
|---|---|
| `main.go` | Web server, limits, SSH sessions, commands |
| `parse.go` | Reads the answers of Junos and VRP |
| `geo.go` | Names and places of the hops |
| `human.go` | Puzzle, proof of work and pass |
| `site.go` | Checks your values and writes them in the page |
| `index.html` | The whole page: style, maps and globe, without a framework |
| `tools/peeringdb.py` | Fetches names and exchanges |

## Contributing

Bug reports and ideas are welcome in the [issues](https://github.com/paolokappa/goline-looking-glass/issues). Before a pull request read the [contributing guide](docs/contributing.md) and run `make check`.

## License and credits

[MIT license](LICENSE). Written by Paolo Caparrelli at GOLINE SA. Fonts, maps, icons and data of others are listed in [THIRD_PARTY.md](THIRD_PARTY.md).

[www.goline.ch](https://www.goline.ch) &nbsp;·&nbsp; [noc@goline.ch](mailto:noc@goline.ch) &nbsp;·&nbsp; [PeeringDB AS202032](https://www.peeringdb.com/asn/202032)
