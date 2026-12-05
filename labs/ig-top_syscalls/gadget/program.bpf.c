// SPDX-License-Identifier: GPL-2.0
//
// top_syscalls - skeleton.
//
// For now this only proves the build/run loop: it hooks every syscall entry,
// applies the standard gadget container filter (-c, --host, ...) and prints
// one line per syscall to the kernel trace pipe.
//
// To fill in (see upstream gadgets/top_file for the pattern):
//   - a key struct (mntns id + pid + syscall nr, ...) and a value struct
//     (struct gadget_process + counts) in a BPF_MAP_TYPE_HASH
//   - GADGET_MAPITER(<datasource>, <map>) so ig reads and clears it each interval
//   - the matching datasource/fields in gadget.yaml (ig image build --update-metadata)

#include <vmlinux.h>
#include <bpf/bpf_helpers.h>

#include <gadget/filter.h>
#include <gadget/macros.h>
#include <gadget/types.h>

SEC("tracepoint/raw_syscalls/sys_enter")
int ig_topsyscalls_enter(struct trace_event_raw_sys_enter *ctx)
{
	if (gadget_should_discard_data_current())
		return 0;

	bpf_printk("top_syscalls: pid=%d nr=%ld", bpf_get_current_pid_tgid() >> 32,
		   ctx->id);
	return 0;
}

char LICENSE[] SEC("license") = "GPL";
