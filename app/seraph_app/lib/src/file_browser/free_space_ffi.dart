import 'dart:convert' show utf8;
import 'dart:ffi' as ffi;
import 'dart:io' show Platform;

/// `statvfs` free-space lookup (research.md R3's Send free-space check)
/// through dart:ffi, answering `f_bfree * f_frsize` bytes free on the
/// volume holding [path]. Returns null when the platform cannot answer
/// (no FFI, a path that does not exist, or fields that do not read sane) -
/// the caller then does not refuse.
///
/// This file imports dart:ffi, which dart2js does not have: it is only
/// reachable through file_service.dart's conditional import
/// (`if (dart.library.ffi)`), which picks the null stub on Web. Send is
/// Android-only anyway (FR-010), so Web never asks.
int? freeSpaceBytesFfi(String path) {
  if (!(Platform.isAndroid ||
      Platform.isIOS ||
      Platform.isLinux ||
      Platform.isMacOS)) {
    return null;
  }
  try {
    final dylib = ffi.DynamicLibrary.process();
    final statvfs = dylib.lookupFunction<
        ffi.Int32 Function(ffi.Pointer<ffi.Char>, ffi.Pointer<ffi.Void>),
        int Function(ffi.Pointer<ffi.Char>, ffi.Pointer<ffi.Void>)>(
        'statvfs');
    // dart:ffi alone has no allocator, and package:ffi is not a dependency
    // of this app (research.md R3: no new Dart dependencies), so malloc and
    // free come from the C heap the same way: looked up in the process's
    // own libraries, where libc's always are.
    final malloc = dylib.lookupFunction<
        ffi.IntPtr Function(ffi.IntPtr), int Function(int)>('malloc');
    final free = dylib.lookupFunction<
        ffi.Void Function(ffi.IntPtr), void Function(int)>('free');
    final bufAddr = malloc(64);
    final bytes = utf8.encode(path);
    final cPathAddr = malloc(bytes.length + 1);
    try {
      final buf = ffi.Pointer<ffi.Uint8>.fromAddress(bufAddr);
      final cPath = ffi.Pointer<ffi.Uint8>.fromAddress(cPathAddr);
      for (var i = 0; i < bytes.length; i++) {
        cPath[i] = bytes[i];
      }
      cPath[bytes.length] = 0;
      if (statvfs(cPath.cast(), buf.cast<ffi.Void>()) != 0) {
        return null;
      }
      // The fields are `long`s: 8 bytes on the 64-bit Android and iOS
      // targets this app ships, 4 on 32-bit. Read the 64-bit layout first
      // and keep it when it looks sane; otherwise the 32-bit layout; null
      // when neither does.
      final wide = _statvfsFree(buf, wide: true);
      if (wide != null) {
        return wide;
      }
      return _statvfsFree(buf, wide: false);
    } finally {
      free(bufAddr);
      free(cPathAddr);
    }
  } catch (_) {
    return null;
  }
}

/// `f_bfree * f_frsize` from a statvfs buffer under one word-size layout,
/// or null when the fields do not look sane (f_frsize is a small power of
/// two and f_bfree <= f_blocks). 64-bit layout: f_bsize(0), f_frsize(8),
/// f_blocks(16), f_bfree(24), f_bavail(32); 32-bit: the same fields at
/// half the offsets (f_frsize(4), f_blocks(8), f_bfree(12)).
int? _statvfsFree(ffi.Pointer<ffi.Uint8> buf, {required bool wide}) {
  int read(int offset) => wide
      ? (buf.cast<ffi.Uint64>() + offset ~/ 8).value
      : (buf.cast<ffi.Uint32>() + offset ~/ 4).value;
  final frsize = read(wide ? 8 : 4);
  final blocks = read(wide ? 16 : 8);
  final bfree = read(wide ? 24 : 12);
  if (frsize == 0 || frsize > (1 << 24) || bfree > blocks) {
    return null;
  }
  return bfree * frsize;
}