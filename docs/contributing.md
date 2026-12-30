# Contributing

Bug reports, ideas and code are welcome.

## Report a bug

Open an [issue](https://github.com/paolokappa/goline-looking-glass/issues) with the version, the model and software of the router, what you asked and what came back. Before you paste an output take out addresses, names and passwords that are yours.

A security problem goes to [noc@goline.ch](mailto:noc@goline.ch), not in a public issue.

## Send code

```bash
git clone https://github.com/YOUR-USER/goline-looking-glass.git
cd goline-looking-glass
make setup      # creates config.json from the example
make check      # format, vet and tests
make build
./build/looking-glass      # needs your config.json and known_hosts
```

1. Work on a branch of your fork.
2. Run `make check`, and add a test for what you change.
3. Open a pull request that says what changes and why.

A new router family needs its commands in `generateCommand` (`main.go`), its answers in `parse.go`, its name in `loadConfig`, and a test that shows that only addresses reach the router.

The files in `testdata` have the form of real answers with invented content. Do the same with yours: addresses from 192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24 and 2001:db8::/32, AS numbers from 64496 to 64511, names under `example.net`.

To try the places with the MaxMind databases: `GEO_CITY=/path/City.mmdb GEO_ASN=/path/ASN.mmdb go test ./...`

Never commit `config.json`: it holds passwords, and Git ignores it here. The same goes for `known_hosts` and `data/`.
