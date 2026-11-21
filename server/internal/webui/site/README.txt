The release script (deploy/build-release.sh or .ps1) copies the dashboard build here
before `go build`, so the binary serves it. This file keeps the directory in git; a binary
built with only this file serves no dashboard (the API still works).
