# Security policy

## Supported versions

Security fixes go into the latest release.

## Report a vulnerability

Use GitHub private vulnerability reporting: open the repository's Security tab and choose **Report a vulnerability**. Do not open a public issue for a security problem.

Include the `ger --version` output, the command or MCP request that triggers the problem, and the impact you expect. Do not include real credentials or customer data.

## Verify a release

Each release archive is listed in `checksums.txt`, and the release workflow records a build provenance attestation for those files. Verify a download with:

```sh
gh attestation verify ger_<version>_<os>_<arch>.tar.gz --repo aaronshaf/ger
```

## Handling of credentials

`ger` reads credentials from `~/.ger/config.json` or the `GERRIT_*` environment variables and sends them only to the configured Gerrit host. `ger mcp --http` binds to loopback by default, checks `Host` and `Origin`, and needs `GER_MCP_TOKEN` as a bearer token on any other address.
