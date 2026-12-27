//go:build ignore

// Records where the guarded namespace's pods connect to. It only observes: every
// program lets the call through unchanged.
//
// TCP uses the cgroup connect hooks, which see the address the app asked for, before
// kube-proxy rewrites it. UDP uses the send functions instead of connect, because
// resolvers "connect" UDP sockets just to choose a source address and send nothing.

#include <linux/bpf.h>
#include <bpf/bpf_core_read.h>
#include <bpf/bpf_endian.h>
#include <bpf/bpf_helpers.h>
#include <bpf/bpf_tracing.h>

#define AF_INET 2
#define AF_INET6 10
#define TCP 6
#define UDP 17
#define MPTCP 262

#define MAX_LEVELS 16
#define UDP_REPEAT_NS (60ULL * 1000000000ULL)

// Only the kernel fields that are read. CO-RE finds their real offsets at load time.
#pragma clang attribute push(__attribute__((preserve_access_index)), apply_to = record)
struct in6_addr {
	union {
		__u8 u6_addr8[16];
	} in6_u;
};
struct sock_common {
	__be32 skc_daddr;
	__be16 skc_dport;
	struct in6_addr skc_v6_daddr;
};
struct sock {
	struct sock_common __sk_common;
};
struct msghdr {
	void *msg_name;
};
#pragma clang attribute pop

struct sockaddr_any {
	__u16 family;
	__be16 port;
	__be32 v4; // flow label in the IPv6 form
	__u8 v6[16];
};

enum verdict { OUTSIDE = 0, WATCH = 1, IGNORE = 2, UNKNOWN = 3 };

struct event {
	__u64 pod_cgroup;
	__u64 cgroup;
	__u8 addr[16]; // IPv4 is stored as ::ffff:a.b.c.d
	__u32 pid;
	__u16 port;
	__u8 protocol;
	__u8 pad;
	char comm[16];
};

struct flow {
	__u64 cookie;
	__u8 addr[16];
	__u32 port;
	__u32 pad;
};

// Pod cgroup ID to WATCH or IGNORE. User space adds pods of the guarded namespace only.
struct {
	__uint(type, BPF_MAP_TYPE_HASH);
	__uint(max_entries, 4096);
	__type(key, __u64);
	__type(value, __u32);
} pods SEC(".maps");

// Attempts by cgroups user space has not classified. Holds a count and no address, so
// nothing is learned about other namespaces. If the cgroup turns out to be one of ours,
// the count is added to the lost events.
struct {
	__uint(type, BPF_MAP_TYPE_LRU_HASH);
	__uint(max_entries, 4096);
	__type(key, __u64);
	__type(value, __u64);
} unclassified SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_LRU_HASH);
	__uint(max_entries, 65536);
	__type(key, struct flow);
	__type(value, __u64);
} recent_udp SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_RINGBUF);
	__uint(max_entries, 1 << 20);
	__type(value, struct event);
} events SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_PERCPU_ARRAY);
	__uint(max_entries, 1);
	__type(key, __u32);
	__type(value, __u64);
} lost SEC(".maps");

volatile const __u64 kubepods_cgroup;
volatile __u32 enabled; // set once the collector knows about this sensor

static __always_inline void set_v4(__u8 *addr, __be32 v4)
{
	__builtin_memset(addr, 0, 10);
	addr[10] = 0xff;
	addr[11] = 0xff;
	__builtin_memcpy(addr + 12, &v4, 4);
}

static __always_inline int stays_in_pod(const __u8 *a)
{
	__u64 high, low;
	__builtin_memcpy(&high, a, 8);
	__builtin_memcpy(&low, a + 8, 8);
	if (high)
		return 0;
	if (low == 0 || low == bpf_cpu_to_be64(1)) // :: and ::1
		return 1;
	return a[8] == 0 && a[9] == 0 && a[10] == 0xff && a[11] == 0xff &&
	       (a[12] == 127 || (a[12] | a[13] | a[14] | a[15]) == 0);
}

static __always_inline __u32 find_pod(__u64 *pod)
{
	__u32 verdict = OUTSIDE;
	for (int level = 0; level < MAX_LEVELS; level++) {
		__u64 id = bpf_get_current_ancestor_cgroup_id(level);
		if (!id)
			break;
		if (id == kubepods_cgroup)
			verdict = UNKNOWN;
		__u32 *known = bpf_map_lookup_elem(&pods, &id);
		if (known) {
			*pod = id;
			return *known;
		}
	}
	return verdict;
}

static __always_inline void count_unclassified(void)
{
	int below = 0;
	for (int level = 0; level < MAX_LEVELS; level++) {
		__u64 one = 1, id = bpf_get_current_ancestor_cgroup_id(level);
		if (!id)
			break;
		if (below) {
			__u64 *n = bpf_map_lookup_elem(&unclassified, &id);
			if (n)
				__sync_fetch_and_add(n, 1);
			else
				bpf_map_update_elem(&unclassified, &id, &one, BPF_ANY);
		}
		if (id == kubepods_cgroup)
			below = 1;
	}
}

// record returns 0 if the event was lost.
static __always_inline int record(__u64 pod, const __u8 *addr, __u16 port, __u8 protocol)
{
	struct event *e = bpf_ringbuf_reserve(&events, sizeof(*e), 0);
	if (!e) {
		__u32 zero = 0;
		__u64 *n = bpf_map_lookup_elem(&lost, &zero);
		if (n)
			__sync_fetch_and_add(n, 1);
		return 0;
	}
	e->pod_cgroup = pod;
	e->cgroup = bpf_get_current_cgroup_id();
	__builtin_memcpy(e->addr, addr, 16);
	e->pid = bpf_get_current_pid_tgid() >> 32;
	e->port = port;
	e->protocol = protocol;
	e->pad = 0;
	bpf_get_current_comm(e->comm, sizeof(e->comm));
	bpf_ringbuf_submit(e, 0);
	return 1;
}

static __always_inline void tcp(struct bpf_sock_addr *ctx, const __u8 *addr)
{
	__u64 pod = 0;
	if (!enabled || (ctx->protocol != TCP && ctx->protocol != MPTCP) || stays_in_pod(addr))
		return;
	switch (find_pod(&pod)) {
	case WATCH:
		record(pod, addr, bpf_ntohs((__be16)ctx->user_port), TCP);
		break;
	case UNKNOWN:
		count_unclassified();
	}
}

SEC("cgroup/connect4")
int connect4(struct bpf_sock_addr *ctx)
{
	__u8 addr[16];
	set_v4(addr, ctx->user_ip4);
	tcp(ctx, addr);
	return 1;
}

SEC("cgroup/connect6")
int connect6(struct bpf_sock_addr *ctx)
{
	__u32 addr[4];
	addr[0] = ctx->user_ip6[0];
	addr[1] = ctx->user_ip6[1];
	addr[2] = ctx->user_ip6[2];
	addr[3] = ctx->user_ip6[3];
	tcp(ctx, (__u8 *)addr);
	return 1;
}

static __always_inline void udp(struct sock *sk, struct msghdr *msg, int v6)
{
	struct flow f = {};
	__u64 pod = 0;
	__be16 port;

	if (!enabled)
		return;
	void *name = BPF_CORE_READ(msg, msg_name);
	if (name) {
		struct sockaddr_any to = {};
		// sockaddr_in is 16 bytes, so read the longer form only when it is there.
		if (bpf_probe_read_kernel(&to, 8, name))
			return;
		port = to.port;
		if (to.family == AF_INET6) {
			if (bpf_probe_read_kernel(&to, sizeof(to), name))
				return;
			__builtin_memcpy(f.addr, to.v6, 16);
		} else {
			set_v4(f.addr, to.v4);
		}
	} else {
		port = BPF_CORE_READ(sk, __sk_common.skc_dport);
		if (v6)
			BPF_CORE_READ_INTO(&f.addr, sk, __sk_common.skc_v6_daddr.in6_u.u6_addr8);
		else
			set_v4(f.addr, BPF_CORE_READ(sk, __sk_common.skc_daddr));
	}
	if (!port || stays_in_pod(f.addr))
		return;
	switch (find_pod(&pod)) {
	case WATCH:
		break;
	case UNKNOWN:
		count_unclassified();
		return;
	default:
		return;
	}

	// One event per socket and destination a minute, not one per datagram.
	f.cookie = bpf_get_socket_cookie(sk);
	f.port = bpf_ntohs(port);
	__u64 now = bpf_ktime_get_ns();
	__u64 *last = bpf_map_lookup_elem(&recent_udp, &f);
	if (last && now - *last < UDP_REPEAT_NS)
		return;
	if (record(pod, f.addr, f.port, UDP))
		bpf_map_update_elem(&recent_udp, &f, &now, BPF_ANY);
}

SEC("fentry/udp_sendmsg")
int BPF_PROG(udp4_send, struct sock *sk, struct msghdr *msg)
{
	udp(sk, msg, 0);
	return 0;
}

SEC("fentry/udpv6_sendmsg")
int BPF_PROG(udp6_send, struct sock *sk, struct msghdr *msg)
{
	udp(sk, msg, 1);
	return 0;
}

char LICENSE[] SEC("license") = "Dual MIT/GPL";
