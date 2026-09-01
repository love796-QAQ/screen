#!/usr/bin/env python3
"""Fix the El Torito validation entry written by xorriso 1.5.6 mkisofs
emulation: it starts with "01 ef" but OVMF's ElToritoDxe requires "55 aa"
indicator (plus platform id at byte 2). Also verifies the EFI image's load
size was written (it is, as long as the image is smaller than 32MiB-512).

Usage: python3 patch-eltorito-size.py <output.iso>
"""
import struct
import sys

SECTOR = 2048


def u32(b, o):
    return struct.unpack_from('<I', b, o)[0]


path = sys.argv[1]
with open(path, 'r+b') as f:
    cat_lba = None
    for lba in range(16, 48):
        f.seek(lba * SECTOR)
        s = f.read(SECTOR)
        if s[1:6] == b'CD001' and s[0] == 0:
            cat_lba = u32(s, 71)
            break
    if cat_lba is None:
        raise SystemExit('boot record not found')

    f.seek(cat_lba * SECTOR)
    cat = bytearray(f.read(64))

    if cat[0:2] == b'\x55\xaa':
        print('validation entry already spec-formatted')
    else:
        print('validation entry was: %s' % cat[0:4].hex())
        cat[0] = 0x55
        cat[1] = 0xAA
        cat[2] = 0xEF            # platform: EFI
        csum = (0x10000 - sum(cat[:28]) - sum(cat[30:32])) & 0xFFFF
        cat[28:30] = struct.pack('<H', csum)
        f.seek(cat_lba * SECTOR)
        f.write(bytes(cat[:64]))
        print('patched validation entry at catalog LBA %d, checksum=0x%04x' % (cat_lba, csum))

    nsect = struct.unpack_from('<H', cat, 38)[0]
    rba = u32(cat, 40)
    if nsect == 0:
        print('WARNING: EFI image load size is 0 (image too large?)')
    else:
        print('EFI image: nsect=%d (512-byte units) rba=%d' % (nsect, rba))
