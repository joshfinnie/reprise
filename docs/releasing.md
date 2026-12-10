# Releasing

Releases are Docker images on the GitHub Container Registry, built by [`.github/workflows/release.yml`](../.github/workflows/release.yml).

To publish a version, tag the commit and push the tag:

```sh
git tag v1.2.0
git push origin v1.2.0
```

The workflow runs the tests, then builds the image for `linux/amd64` and `linux/arm64` and pushes it as `ghcr.io/joshfinnie/reprise` with the tags `1.2.0`, `1.2`, and `latest`. The tag also becomes the version that `reprise version` prints.

Tags must look like `v1.2.3`; anything else doesn't start a release.

## Visibility

The image takes the repository's visibility, so it's public because the repository is. It's also linked to the repository through its `org.opencontainers.image.source` label, which puts it in the repo's sidebar under **Packages**. A fork that publishes from a private repository gets a private image, which needs to be made public under the package's settings before others can pull it.

## Release notes

After the image is published, create the release page so visitors see what changed:

```sh
gh release create v1.2.0 --title "Reprise 1.2.0" --notes-file notes.md
```
