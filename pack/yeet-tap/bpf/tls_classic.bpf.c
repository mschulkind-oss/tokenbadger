// SPDX-License-Identifier: MIT
// Classic OpenSSL / BoringSSL SSL_write & SSL_read uprobes for TokenBadger pack/yeet-tap.

#include "tls_common.h"

SEC("uprobe")
int BPF_UPROBE(uprobe_ssl_write)
{
	return enter_ssl_rw(ctx, TLS_DIR_WRITE, 0);
}

SEC("uretprobe")
int BPF_URETPROBE(uretprobe_ssl_write)
{
	return exit_ssl_rw(ctx, TLS_DIR_WRITE);
}

SEC("uprobe")
int BPF_UPROBE(uprobe_ssl_read)
{
	return enter_ssl_rw(ctx, TLS_DIR_READ, 0);
}

SEC("uretprobe")
int BPF_URETPROBE(uretprobe_ssl_read)
{
	return exit_ssl_rw(ctx, TLS_DIR_READ);
}
