# Licensing

Syntaxis is GPL-2.0-or-later (see [LICENSE](../LICENSE)). "Or later" is needed because some dependencies, including the Docker client SDK, are Apache-2.0, which is compatible with GPLv3 but not GPL-2.0-only. `internal/seccomp/default.json` is Docker's default system call filter from [moby/profiles](https://github.com/moby/profiles), also Apache-2.0.

Third-party tools in the optional sandbox images keep their own licences.
