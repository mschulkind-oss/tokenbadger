// SPDX-License-Identifier: MIT
// OpenSSL 1.1.1+ / 3.x SSL_write_ex & SSL_read_ex uprobes for TokenBadger pack/yeet-tap.
// Kept in a separate object so targets without _ex symbols (e.g. BoringSSL) attach cleanly.

#include "tls_common.h"

SEC("uprobe")
int BPF_UPROBE(uprobe_ssl_write_ex)
{
	return enter_ssl_rw(ctx, TLS_DIR_WRITE, 1);
}

SEC("uretprobe")
int BPF_URETPROBE(uretprobe_ssl_write_ex)
{
	return exit_ssl_rw(ctx, TLS_DIR_WRITE);
}

SEC("uprobe")
int BPF_UPROBE(uprobe_ssl_read_ex)
{
	return enter_ssl_rw(ctx, TLS_DIR_READ, 1);
}

SEC("uretprobe")
int BPF_URETPROBE(uretprobe_ssl_read_ex)
{
	return exit_ssl_rw(ctx, TLS_DIR_READ);
}
