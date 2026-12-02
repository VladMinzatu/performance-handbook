#!/usr/bin/env python3
"""Replace the raw user-space addresses in bpftrace output with function names.

bpftrace looks binaries up by their path in its own mount namespace, so it
can't name functions in a binary that only exists inside another container.
This reads the process's memory map from /proc/<pid>/maps and each mapped
file through /proc/<pid>/root, so it finds the same files the process runs.

    bpftrace ... | python3 symbolize.py <pid>

Each line holding only an address, as `ustack` prints it, is replaced by the
name of the function containing it. Addresses in a library are prefixed with
the library's file name (`libc.so.6:memcpy`). Addresses with no symbol are
shown as `[file]`. Rust's legacy symbol mangling is decoded, without the
hash suffix. Needs to run while the process is still alive.
"""

import bisect
import os
import re
import struct
import sys


def parse_maps(pid):
    """Executable file mappings: (start, end, file offset, path)."""
    maps = []
    with open(f"/proc/{pid}/maps") as f:
        for line in f:
            parts = line.split(maxsplit=5)
            if len(parts) < 6 or "x" not in parts[1] or not parts[5].startswith("/"):
                continue
            start, end = (int(x, 16) for x in parts[0].split("-"))
            maps.append((start, end, int(parts[2], 16), parts[5].strip()))
    return maps


class Elf:
    """Function symbols and load segments of a 64-bit little-endian ELF file."""

    def __init__(self, path):
        with open(path, "rb") as f:
            data = f.read()
        if data[:4] != b"\x7fELF" or data[4] != 2:
            raise ValueError("not a 64-bit ELF file")
        phoff, shoff = struct.unpack_from("<QQ", data, 0x20)
        phentsize, phnum, shentsize, shnum = struct.unpack_from("<HHHH", data, 0x36)

        self.loads = []  # (p_offset, p_vaddr, p_filesz)
        for i in range(phnum):
            p_type, _, p_offset, p_vaddr, _, p_filesz = struct.unpack_from(
                "<IIQQQQ", data, phoff + i * phentsize)
            if p_type == 1:  # PT_LOAD
                self.loads.append((p_offset, p_vaddr, p_filesz))

        sections = [struct.unpack_from("<IIQQQQIIQQ", data, shoff + i * shentsize)
                    for i in range(shnum)]
        syms = {}
        # .symtab (2) when the binary has one, .dynsym (11) as a fallback,
        # e.g. for a stripped libc.
        for wanted in (2, 11):
            for _, sh_type, _, _, off, size, link, _, _, entsize in sections:
                if sh_type != wanted:
                    continue
                stroff = sections[link][4]
                for j in range(size // entsize):
                    st_name, st_info, _, _, st_value, st_size = struct.unpack_from(
                        "<IBBHQQ", data, off + j * entsize)
                    if st_info & 0xF != 2 or st_value == 0:  # STT_FUNC
                        continue
                    end = data.index(b"\0", stroff + st_name)
                    name = data[stroff + st_name:end].decode(errors="replace")
                    syms.setdefault(st_value, (st_size, name))
            if syms:
                break
        self.addrs = sorted(syms)
        self.syms = [syms[a] for a in self.addrs]

    def vaddr(self, file_offset):
        for p_offset, p_vaddr, p_filesz in self.loads:
            if p_offset <= file_offset < p_offset + p_filesz:
                return file_offset - p_offset + p_vaddr
        return None

    def lookup(self, vaddr):
        i = bisect.bisect_right(self.addrs, vaddr) - 1
        if i < 0:
            return None
        size, name = self.syms[i]
        if size and vaddr >= self.addrs[i] + size:
            return None
        return name


ESCAPES = {"$LT$": "<", "$GT$": ">", "$C$": ",", "$RF$": "&", "$BP$": "*",
           "$SP$": "@", "$LP$": "(", "$RP$": ")", "$u20$": " ", "$u27$": "'",
           "$u5b$": "[", "$u5d$": "]", "$u7b$": "{", "$u7d$": "}", "$u7e$": "~"}


def demangle(name):
    """Decode Rust's legacy mangling (_ZN...E), dropping the hash suffix."""
    # LLVM adds a ".llvm.<n>" suffix to functions it made local to one unit.
    name = re.sub(r"\.llvm\.\d+$", "", name)
    m = re.match(r"_ZN(.*)E$", name)
    if not m:
        return name
    rest, parts = m.group(1), []
    while rest:
        n = re.match(r"\d+", rest)
        if not n:
            return name
        length = int(n.group())
        parts.append(rest[n.end():n.end() + length])
        rest = rest[n.end() + length:]
    if parts and re.fullmatch(r"h[0-9a-f]{16}", parts[-1]):
        parts.pop()
    out = "::".join(p[1:] if p.startswith("_$") else p for p in parts)
    for k, v in ESCAPES.items():
        out = out.replace(k, v)
    return out.replace("..", "::")


def main():
    pid = sys.argv[1]
    maps = parse_maps(pid)
    starts = [m[0] for m in maps]
    elfs, main_exe = {}, os.readlink(f"/proc/{pid}/exe")

    def resolve(addr):
        i = bisect.bisect_right(starts, addr) - 1
        if i < 0 or addr >= maps[i][1]:
            return None
        start, _, offset, path = maps[i]
        if path not in elfs:
            try:
                elfs[path] = Elf(f"/proc/{pid}/root{path}")
            except (OSError, ValueError):
                elfs[path] = None
        elf, short = elfs[path], path.rsplit("/", 1)[-1]
        name = elf and elf.vaddr(addr - start + offset) is not None and \
            elf.lookup(elf.vaddr(addr - start + offset))
        if not name:
            return f"[{short}]"
        name = demangle(name)
        return name if path == main_exe else f"{short}:{name}"

    for line in sys.stdin:
        m = re.fullmatch(r"(\s+)0x([0-9a-f]+)\n?", line)
        if m:
            name = resolve(int(m.group(2), 16))
            if name:
                line = f"{m.group(1)}{name}\n"
        sys.stdout.write(line)


if __name__ == "__main__":
    main()
