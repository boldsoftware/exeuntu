# exeuntu

exeuntu is available at http://ghcr.io/boldsoftware/exeuntu

exeuntu is the default base image for [exe.dev](https://exe.dev/). It is kitted-out
for developers, based on ubuntu24.04, and includes systemd.

We believe that minimal containers make for terrible developer (and agent)
experiences, so exeuntu includes a lot of stuff, mostly from apt.

You can build exeuntu with Docker, but running it, including systemd, is
difficult with Docker.

exeuntu26, exeuntu on ubuntu26.04 (Dockerfile.exeuntu26), is available for amd64
at http://ghcr.io/boldsoftware/exeuntu26

Both are built for arm64 too, tagged latest-arm64, main-arm64 and
main-<commit>-arm64.

