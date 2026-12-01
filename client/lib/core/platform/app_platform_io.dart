import 'dart:io' show Platform;

/// Android or iOS, as the operating system reports it.
bool get isMobileOperatingSystem => Platform.isAndroid || Platform.isIOS;
