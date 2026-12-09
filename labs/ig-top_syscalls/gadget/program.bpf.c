// SPDX-License-Identifier: GPL-2.0
//
// top_syscalls: periodically report syscall counts per process and syscall.
//
// Every syscall entry in a selected container bumps a counter in a hash map
// keyed by (pid, syscall). GADGET_MAPITER makes ig read the map every
// --map-fetch-interval, emit the entries as one batch on the "syscalls"
// datasource, and clear it, so each batch holds the counts for one interval.
// Sorting (--sort) and top-N (--max-entries) come from ig's operators.

#include <vmlinux.h>
#include <bpf/bpf_helpers.h>

#include <gadget/common.h>
#include <gadget/filter.h>
#include <gadget/macros.h>
#include <gadget/types.h>

#define MAX_ENTRIES 10240

struct syscall_key {
	// Members prefixed with __ only group the counts: ig skips them when it
	// builds the datasource fields, so they never reach the output.
	__u32 __pid;
	// gadget_syscall: ig's formatter adds a "syscall" field with the name
	// (SYS_FUTEX, ...), resolved for the host's architecture.
	gadget_syscall syscall_raw;
};

struct syscall_stat {
	struct gadget_process proc;
	__u64 count;
};

static const struct syscall_stat zero_value = {};

struct {
	__uint(type, BPF_MAP_TYPE_HASH);
	__uint(max_entries, MAX_ENTRIES);
	__type(key, struct syscall_key);
	__type(value, struct syscall_stat);
} stats SEC(".maps");

GADGET_MAPITER(syscalls, stats);

SEC("tracepoint/raw_syscalls/sys_enter")
int ig_topsyscalls_enter(struct trace_event_raw_sys_enter *ctx)
{
	struct syscall_key key = {};
	struct syscall_stat *stat;

	// Container / host / pid / comm filters (-c, --host, ...).
	if (gadget_should_discard_data_current())
		return 0;

	key.__pid = bpf_get_current_pid_tgid() >> 32;
	key.syscall_raw = ctx->id;

	stat = bpf_map_lookup_elem(&stats, &key);
	if (!stat) {
		// First call for this (pid, syscall) in this interval: insert a
		// zeroed entry and fill in the process info once. BPF_NOEXIST so a
		// concurrent insert from another CPU isn't overwritten. If the map
		// is full the second lookup fails and the event is dropped.
		bpf_map_update_elem(&stats, &key, &zero_value, BPF_NOEXIST);
		stat = bpf_map_lookup_elem(&stats, &key);
		if (!stat)
			return 0;
		gadget_process_populate(&stat->proc);
	}
	__sync_fetch_and_add(&stat->count, 1);
	return 0;
}

char LICENSE[] SEC("license") = "GPL";
