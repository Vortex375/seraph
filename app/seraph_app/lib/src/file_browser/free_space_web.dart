/// The Web build's free-space stub: dart:ffi is not available on dart2js,
/// and Send never runs on Web (the Send tile is Android-only, FR-010), so
/// the free-space answer is always "cannot report" and the caller does not
/// refuse. The native implementation (`free_space_ffi.dart`) is selected by
/// file_service.dart's conditional import wherever dart:ffi exists.
int? freeSpaceBytesFfi(String path) => null;