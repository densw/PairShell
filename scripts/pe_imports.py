"""Read eager DLL imports from a PE file without loading it or requiring packages."""
from pathlib import Path
import struct


def imported_dlls(path):
    data = Path(path).read_bytes()
    if data[:2] != b'MZ':
        raise ValueError('Not a Windows PE executable')
    pe, = struct.unpack_from('<I', data, 0x3c)
    if data[pe:pe + 4] != b'PE\0\0':
        raise ValueError('Invalid PE signature')
    sections, = struct.unpack_from('<H', data, pe + 6)
    optional_size, = struct.unpack_from('<H', data, pe + 20)
    optional = pe + 24
    magic, = struct.unpack_from('<H', data, optional)
    directories = {0x10b: 96, 0x20b: 112}.get(magic)
    if directories is None:
        raise ValueError('Unsupported PE optional header')
    import_rva, import_size = struct.unpack_from('<II', data, optional + directories + 8)
    if not import_rva or not import_size:
        return []

    def offset(rva):
        for index in range(sections):
            section = optional + optional_size + index * 40
            virtual_size, address, raw_size, raw = struct.unpack_from('<IIII', data, section + 8)
            if address <= rva < address + max(virtual_size, raw_size):
                result = raw + rva - address
                if result >= len(data):
                    raise ValueError('PE directory exceeds file bounds')
                return result
        raise ValueError('PE directory lies outside mapped sections')

    descriptor = offset(import_rva)
    names = []
    for index in range(min(import_size // 20 + 1, 4096)):
        fields = struct.unpack_from('<IIIII', data, descriptor + index * 20)
        if not any(fields):
            return names
        name = offset(fields[3])
        end = data.index(b'\0', name, min(name + 256, len(data)))
        names.append(data[name:end].decode('ascii'))
    raise ValueError('PE import directory is not terminated')
