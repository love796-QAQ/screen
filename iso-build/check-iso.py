#!/usr/bin/env python3
"""Inspect UEFI/Secure-Boot boot structure of a kiosk installer ISO (pure Python, no deps).

Usage: python check-iso.py <file.iso> [more.iso ...]
Prints: key ISO9660 paths, El Torito boot entries, FAT contents of each EFI
boot image, and PE signature status + identity strings of every EFI binary
found (inside boot images and in the ISO tree).
"""
import struct, sys

SECTOR = 2048

def u16(b, o): return struct.unpack_from('<H', b, o)[0]
def u32(b, o): return struct.unpack_from('<I', b, o)[0]
def u64(b, o): return struct.unpack_from('<Q', b, o)[0]

class Iso:
    def __init__(self, path):
        self.path = path
        self.f = open(path, 'rb')
        self.files = {}
        self.boot_entries = []
        self.efi_binaries = []   # (label, bytes)

    def sector(self, lba):
        self.f.seek(lba * SECTOR)
        return self.f.read(SECTOR)

    def parse_vd(self):
        for lba in range(16, 48):
            s = self.sector(lba)
            if s[1:6] != b'CD001':
                continue
            t = s[0]
            if t == 1:
                self.pvd_root = s[156:190]
            elif t == 2:
                if not hasattr(self, 'joliet_root'):
                    self.joliet_root = s[156:190]
            elif t == 0:
                self.parse_boot_catalog(u32(s, 71))

    def parse_boot_catalog(self, lba):
        s = self.sector(lba)
        # xorriso writes an EFI validation entry as "01 ef ... 55 aa"
        v = s[0:32]
        if v[0:2] not in (b'\x55\xaa', b'\x01\xef'):
            print('    (boot catalog at LBA %d does not start with 55AA or 01EF)' % lba)
            return
        platform = v[2] if v[0:2] == b'\x55\xaa' else 0xEF
        self.boot_entries.append(('BIOS' if platform == 0 else 'EFI', u32(s, 40), u16(s, 38)))
        # section headers + entries
        off = 64
        while off + 32 <= 512:
            h = s[off:off+32]
            if h[0] == 0x91:
                num = u16(h, 4)
                base = off + 32
                for i in range(num):
                    e = s[base + i*32: base + (i+1)*32]
                    if e[0] == 0x88:
                        self.boot_entries.append(('EFI' if h[2] == 0xEF else 'BIOS' if h[2] == 0 else 'plat%02x' % h[2],
                                                  u32(e, 8), u16(e, 6)))
                off = base + num * 32
            elif h[0] in (0x88, 0x00):
                off += 32
            else:
                break

    def walk(self, root_rec, base=''):
        lba, size = u32(root_rec, 2), u32(root_rec, 10)
        pos = 0
        while pos < size:
            d = self.sector(lba + pos // SECTOR)
            off = pos % SECTOR
            while off < SECTOR:
                rlen = d[off]
                if rlen == 0:
                    break
                rec = d[off:off + rlen]
                nl = rec[32]
                name = rec[33:33 + nl]
                flags = rec[25]
                if name == b'\x00':
                    pass
                elif name != b'\x01':
                    rr = None
                    sua = rec[33 + nl:off + rlen]
                    i = 0
                    while i + 4 <= len(sua):
                        if sua[i:i+2] == b'NM' and sua[i+2] >= 5:
                            rr = sua[i+5:i+sua[i+2]].decode('utf-8', 'replace')
                            break
                        i += sua[i+2]
                    if rr is None:
                        rr = name.split(b';')[0].decode('latin-1')
                    path = base + '/' + rr
                    self.files[path] = (u32(rec, 2), u32(rec, 10), bool(flags & 0x02))
                    if flags & 0x02 and not (flags & 0x80):
                        self.walk(rec, path)
                off += rlen
            pos = (pos // SECTOR + 1) * SECTOR

    def read_file(self, lba, size):
        self.f.seek(lba * SECTOR)
        return self.f.read(size)

    def show_tree(self):
        for k in sorted(self.files):
            lba, size, d = self.files[k]
            if any(seg in k.upper() for seg in ('EFI', 'GRUB', 'LIVE', 'ISOLINUX', 'IMG')):
                print('    %-52s %10d  %s' % (k, size, 'dir' if d else 'file'))

    def run(self):
        print('=' * 76)
        print('ISO: %s' % self.path)
        self.parse_vd()
        self.walk(getattr(self, 'joliet_root', None) or self.pvd_root)
        self.show_tree()
        print('  El Torito boot entries:')
        for platform, rba, nsect in self.boot_entries:
            print('    %-5s rba=%d nsect=%d (%d MB)' % (platform, rba, nsect, nsect * SECTOR // 1048576))
            if platform == 'EFI' and nsect > 0:
                img = self.read_file(rba, nsect * SECTOR)
                self.inspect_fat(img, 'El Torito EFI image @rba %d' % rba)
        for k in sorted(self.files):
            lba, size, d = self.files[k]
            if not d and k.upper().endswith(('.EFI', '.IMG')):
                data = self.read_file(lba, size)
                if data[:2] == b'MZ':
                    self.efi_binaries.append((k, data))
                elif k.upper().endswith('.IMG'):
                    self.inspect_fat(data, k)
        for label, data in self.efi_binaries:
            pe_check(data, 'tree: ' + label)
        self.f.close()

    def inspect_fat(self, data, label):
        try:
            fat = Fat(data)
        except Exception as e:
            print('    %s: not a parseable FAT image (%s)' % (label, e))
            return
        print('    %s: %s bps=%d spc=%d total_sectors=%d (%d KB)' %
              (label, fat.ftype, fat.bps, fat.spc, fat.total, fat.total * fat.bps // 1024))
        for path, cluster, fsize, isdir in fat.walk_all():
            print('      /%s cluster=%d size=%d dir=%s' % (path, cluster, fsize, isdir))
            if not isdir and path.split('/')[-1].upper() in ('BOOTX64.EFI', 'GRUBX64.EFI', 'SHIMX64.EFI', 'MMX64.EFI', 'FALLBACK.EFI'):
                self.efi_binaries.append(('%s:/%s' % (label, path), fat.read_file(cluster, fsize)))


class Fat:
    def __init__(self, data):
        self.data = data
        self.bps = u16(data, 11)
        self.spc = data[13]
        if self.bps not in (512, 1024, 2048, 4096) or not 1 <= self.spc <= 128:
            raise ValueError('not a FAT image (bps=%d spc=%d)' % (self.bps, self.spc))
        self.reserved = u16(data, 14)
        self.nfats = data[16]
        self.root_entries = u16(data, 17)
        self.total16 = u16(data, 19)
        self.fat16 = u16(data, 22)
        self.total32 = u32(data, 32)
        self.fat32 = u32(data, 36)
        self.root_cluster = u32(data, 44)
        self.total = self.total16 or self.total32
        self.root_dir_sectors = (self.root_entries * 32 + self.bps - 1) // self.bps
        fsstr = data[82:90].decode('latin-1').strip() or data[54:62].decode('latin-1').strip()
        # FAT12/16 的 fat_size 在 u16@22；u32@36 仅 FAT32 有效（其余为引导代码）
        self.fat_size = self.fat16
        clusters = (self.total - self.reserved - self.nfats * self.fat_size) // self.spc
        if fsstr == 'FAT32' or clusters >= 65525:
            self.ftype = 'FAT32'
            self.fat_size = self.fat32
        elif fsstr == 'FAT12' or clusters < 4085:
            self.ftype = 'FAT12'
        else:
            self.ftype = 'FAT16'
        self.data_start = self.reserved + self.nfats * self.fat_size + (self.root_dir_sectors if self.ftype != 'FAT32' else 0)

    def cluster_off(self, c):
        return self.data_start + (c - 2) * self.spc

    def read_cluster(self, c):
        off = self.cluster_off(c) * self.bps
        return self.data[off:off + self.spc * self.bps]

    def next_cluster(self, c):
        if self.ftype == 'FAT32':
            e = u32(self.data, self.reserved * self.bps + c * 4) & 0x0FFFFFFF
            return e if e >= 2 and e < 0x0FFFFFF8 else None
        elif self.ftype == 'FAT16':
            e = u16(self.data, self.reserved * self.bps + c * 2)
            return e if e >= 2 and e < 0xFFF8 else None
        else:
            e = u16(self.data, self.reserved * self.bps + c * 3 // 2)
            if c & 1: e >>= 4
            else: e &= 0xFFF
            return e if e >= 2 and e < 0xFF8 else None

    def read_file(self, first_cluster, size):
        out = b''
        c = first_cluster
        while c is not None and len(out) < size:
            out += self.read_cluster(c)
            c = self.next_cluster(c)
        return out[:size]

    def _entries(self, data, base):
        for i in range(0, len(data), 32):
            e = data[i:i+32]
            if e[0] == 0: break
            if e[0] == 0xE5 or e[11] in (0x0F, 0x08): continue
            if e[0] == 0x2E and e[1] in (0x20, 0x2E): continue
            name = e[0:8].decode('latin-1').rstrip(' ') + '.' + e[8:11].decode('latin-1').rstrip(' ')
            name = name.rstrip('.')
            cluster = (u16(e, 20) << 16 | u16(e, 26)) if self.ftype == 'FAT32' else u16(e, 26)
            yield (base + '/' + name, cluster, u32(e, 28), bool(e[11] & 0x10))

    def list_dir(self, cluster, base=''):
        """Yield (path, cluster, size, is_dir) for a directory cluster chain."""
        data = b''
        c = cluster
        seen = set()
        while c is not None and c not in seen:
            seen.add(c)
            data += self.read_cluster(c)
            c = self.next_cluster(c)
        yield from self._entries(data, base)

    def walk_all(self):
        out = []
        if self.ftype == 'FAT32':
            stack = [(self.root_cluster, '')]
        else:
            off = (self.reserved + self.nfats * self.fat_size) * self.bps
            root_data = self.data[off:off + self.root_entries * 32]
            stack = [(None, '')]
        while stack:
            cl, base = stack.pop()
            if cl is None:
                entries = self._entries(root_data, base)
            else:
                entries = self.list_dir(cl, base)
            for path, c, fsize, isdir in entries:
                out.append((path, c, fsize, isdir))
                if isdir:
                    stack.append((c, path))
        return out


def pe_check(data, label):
    print('    -- %s' % label)
    if data[:2] != b'MZ':
        print('       not a PE binary (first bytes %s, len %d)' % (data[:8].hex(), len(data)))
        return
    e_lfanew = u32(data, 0x3C)
    if data[e_lfanew:e_lfanew+4] != b'PE\x00\x00':
        print('       MZ but no PE signature'); return
    opt = e_lfanew + 24
    magic = u16(data, opt)
    dd_off = opt + (112 if magic == 0x20B else 96)
    sec_rva = u32(data, dd_off + 32)
    sec_size = u32(data, dd_off + 36)
    signed = sec_size > 8 and sec_rva + sec_size <= len(data)
    print('       PE magic=0x%04x signed=%s cert_size=%d' % (magic, signed, sec_size if signed else 0))
    if signed:
        cert = data[sec_rva:sec_rva + min(sec_size, 4096)]
        print('       WIN_CERT: type=%d length=%d' % (u16(cert, 4), u32(cert, 0)))
        print('       signer CN hint: %s' % extract_cn(cert))
    for needle in (b'shim', b'MokList', b'Verification failed', b'GNU GRUB', b'SBAT', b'grub', b'Debian Secure Boot'):
        if needle in data:
            print('       string: %r' % needle)


def extract_cn(cert):
    """Extract a certificate CommonName from the PKCS#7 blob if visible (best effort)."""
    i = cert.find(b'0\x82')
    found = []
    while i != -1 and len(found) < 3:
        j = cert.find(b'\x0e', i)
        if j != -1 and j + 3 < len(cert):
            ln = cert[j+1]
            if 0 < ln < 128:
                s = cert[j+2:j+2+ln]
                if all(32 <= b < 127 for b in s):
                    found.append(s.decode())
        i = cert.find(b'0\x82', i + 2)
    return ' / '.join(found) or 'n/a'


if __name__ == '__main__':
    for p in sys.argv[1:]:
        Iso(p).run()
