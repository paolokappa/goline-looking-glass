# Router guide

The looking glass enters each router over SSH with a user and a password, and runs a few read commands. Give it a user of its own that can do nothing else. The commands are listed in the [README](../README.md#what-it-can-ask).

The names, addresses and passwords below are examples: replace them.

## Juniper (Junos)

```
set system login class looking-glass permissions view
set system login class looking-glass allow-commands "^(show route|show bgp|ping|traceroute) .*$"
set system login class looking-glass deny-commands "^(configure|request|start|ssh|telnet|clear|restart|file|set) .*$"
set system login user ellegi-goline class looking-glass
set system login user ellegi-goline authentication plain-text-password
```

In `config.json` its `osType` is `junos`.

## Huawei (VRP)

```
aaa
 local-user ellegi-goline password irreversible-cipher changeme!
 local-user ellegi-goline privilege level 1
 local-user ellegi-goline service-type ssh
 quit
ssh user ellegi-goline
ssh user ellegi-goline authentication-type password
ssh user ellegi-goline service-type stelnet
```

In `config.json` its `osType` is `huawei`.

Commands and levels change with model and version: check them on yours before you use them.

## Exchanges and sessions

If your routers have a reverse DNS such as `core1.ix-one.example.net`, `site.domain` and `site.exchanges` in `config.json` show at which exchange a traceroute leaves your network.

The descriptions of the BGP neighbors are public on the page: keep them free of circuit numbers and phone numbers. Sessions that visitors do not need, such as those with a route monitor, go in `hiddenPeers`.

## Who may connect

Accept SSH on the router only from the server of the looking glass, with a filter on the management plane. Use a password that is not used anywhere else. The program keeps at most four sessions open on each router: leave room for them, and for you, in the limit of SSH sessions.

## Try it

From the server of the looking glass:

```bash
ssh ellegi-goline@router1.example.net "show bgp summary"      # Junos
ssh ellegi-goline@router2.example.net "display bgp peer"      # VRP
```

Then open the page and ask the same thing. If the page says that the router is not available, the reason is in the journal: `journalctl -u looking-glass`.

Questions: [noc@goline.ch](mailto:noc@goline.ch)
