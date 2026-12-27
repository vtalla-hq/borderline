package ebpf

// Needs Linux with clang, llvm-strip and the libbpf headers (Debian and Ubuntu package
// libbpf-dev). The output is committed, so building Borderline needs none of them.
//
//go:generate sh -c "go tool bpf2go -tags linux -target bpfel -type event connections bpf/connections.bpf.c -- -O2 -g -Wall -Werror -I/usr/include/$(uname -m)-linux-gnu"
