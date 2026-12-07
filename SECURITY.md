# Security

There is no hosted instance of Marktplaats Monitor any more. This repository is the code only, and it is not actively maintained. If you run it yourself, you are responsible for your own server and its data.

## Reporting a problem

- Open a normal [GitHub issue](../../issues), or
- use GitHub's private vulnerability reporting (the **Security** tab, **Report a vulnerability**) if you would rather not describe it in public.

Leave out secrets and other people's personal data.

There are no guarantees: a report may get a slow answer or none, and there is no promise of a fix. A pull request with the fix is the surest way to get it in. If you run a fork, fix it there first.

## If you run it yourself

- [Operations](docs/OPERATIONS.md): the app key, HTTPS, reverse proxies, backups.
- [The AI buyer's threat model](docs/BUYER-THREATS.md): read it before you let the AI buyer act on a real Marktplaats account. It is off by default.
- [Security checks in CI](docs/DEVELOPMENT.md#security-checks).
