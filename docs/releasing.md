# Releasing

Releases are Docker images on the GitHub Container Registry, built by [`.github/workflows/release.yml`](../.github/workflows/release.yml).

To publish a version, tag the commit and push the tag:

```sh
git tag v1.2.0
git push origin v1.2.0
```

The workflow runs the tests, then builds the image for `linux/amd64` and `linux/arm64` and pushes it as `ghcr.io/joshfinnie/reprise` with the tags `1.2.0`, `1.2`, and `latest`. The tag also becomes the version that `reprise version` prints.

Tags must look like `v1.2.3`; anything else doesn't start a release.

## The first release

GitHub makes a new package private. After the first release finishes, open the package page (your GitHub profile → **Packages** → **reprise**), go to **Package settings**, and change the visibility to **Public**, or nobody else can pull the image. Linking the package to the repository on the same page makes it show up in the repo's sidebar.
