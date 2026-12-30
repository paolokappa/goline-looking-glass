# Changelog

## 3.3.1

First version published in this form.

- **Traceroute on the map.** The hops are drawn while they arrive. Places come from the names of the routers, from the sites of the Internet exchanges, from an optional GeoIP database and from the time of the answers: a place that light could not have reached in that time is never shown.
- **Two routers together**, with the two routes on the same map.
- **BGP route as a constellation**, with the best path lit, the local preference and the RPKI state.
- **BGP sessions** with uptime, routes received, in use and announced. `hiddenPeers` leaves out the ones you do not want to show.
- **Human check without outside services**: a puzzle drawn by the server, or a longer proof of work for who cannot see it. It gives 25 queries in 30 minutes.
- **Save picture and Copy link** for every map.
- **Names** of networks and exchanges from PeeringDB, names of the hops from the DNS, with a cache.
- **Quicker traceroutes**: two seconds for each answer, and the end after six silent hops in a row.
- A new query waits up to eight seconds for the one before of the same visitor to end, so loading the page again is not an error.
- Your network, its place and its contact are in `config.json`, and are checked when the program starts.
