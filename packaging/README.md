# Packaging & Distribution Guide (Homebrew Tap & Bioconda)

This directory contains ready-to-submit distribution templates tracked under issue `#44`.

## 1. Activate the Homebrew Tap (`brew install --cask`)

[`.goreleaser.yaml`](../.goreleaser.yaml) already configures `homebrew_casks` targeting
`luizeduardocarvalho/homebrew-tap` and automatically skips upload until `HOMEBREW_TAP_TOKEN`
is configured.

To enable automatic Homebrew publishing on every `v*` tag:

```bash
# 1. Create the public tap repository once:
gh repo create luizeduardocarvalho/homebrew-tap --public --description "Homebrew tap for GenomeHub"

# 2. Create a fine-grained GitHub PAT with Contents: Read & Write on luizeduardocarvalho/homebrew-tap
#    and store it as HOMEBREW_TAP_TOKEN on luizeduardocarvalho/genomehub:
gh secret set HOMEBREW_TAP_TOKEN --repo luizeduardocarvalho/genomehub
```

On the next tag release (e.g. `v0.4.1` or `v0.5.0`), GoReleaser automatically publishes
`Casks/genomehub.rb` so macOS and Linux users can install with:

```bash
brew install --cask luizeduardocarvalho/tap/genomehub
```

## 2. Submit to Bioconda (`conda install -c bioconda genomehub`)

Files:
- [`bioconda/meta.yaml`](bioconda/meta.yaml) - the current release's source tarball SHA-256, for `linux-64`, `linux-aarch64`, `osx-64` and `osx-arm64`. Keep `{{ compiler('go-nocgo') }}` without a version spec: Bioconda's linter reads the recipe as plain YAML before rendering it, and a trailing `>=1.24` parses as a folded block scalar and fails the build (bioconda-recipes PR 72788; CI checks this).
- [`bioconda/build.sh`](bioconda/build.sh) - pure-Go static build into `${PREFIX}/bin/genomehub`.

Steps to submit:

1. Fork `bioconda/bioconda-recipes` and copy `packaging/bioconda/` to `recipes/genomehub/`.
2. Update `version` and `sha256` in `meta.yaml` to match the release tag you are submitting:
   ```bash
   curl -fsSL https://github.com/luizeduardocarvalho/genomehub/archive/refs/tags/v<VERSION>.tar.gz | shasum -a 256
   ```
3. Open a PR on `bioconda/bioconda-recipes` - Bioconda CI builds and tests all platforms automatically (GenomeHub is licensed under `Apache-2.0`).
