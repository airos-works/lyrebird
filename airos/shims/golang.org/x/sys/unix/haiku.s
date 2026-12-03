// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build haiku && (amd64 || arm64 || riscv64)

#include "textflag.h"

// Trampolines to the libroot functions bound in haiku.go.

TEXT libc_statvfs_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_statvfs(SB)
GLOBL	·libc_statvfs_trampoline_addr(SB), RODATA, $8
DATA	·libc_statvfs_trampoline_addr(SB)/8, $libc_statvfs_trampoline<>(SB)

TEXT libc_fstatvfs_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_fstatvfs(SB)
GLOBL	·libc_fstatvfs_trampoline_addr(SB), RODATA, $8
DATA	·libc_fstatvfs_trampoline_addr(SB)/8, $libc_fstatvfs_trampoline<>(SB)

TEXT libc_ioctl_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_ioctl(SB)
GLOBL	·libc_ioctl_trampoline_addr(SB), RODATA, $8
DATA	·libc_ioctl_trampoline_addr(SB)/8, $libc_ioctl_trampoline<>(SB)
