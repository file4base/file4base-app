import 'package:file4base_client/core/platform/app_platform_io.dart'
    if (dart.library.js_interop) 'package:file4base_client/core/platform/app_platform_web.dart'
    as platform;
import 'package:flutter/foundation.dart' show visibleForTesting;

/// Overrides [isMobileApp] in tests; null uses the platform.
@visibleForTesting
bool? debugMobileAppOverride;

/// Whether this is File4Base Mobile: the app on Android or iOS (phones and
/// tablets). As FileMaker Go, it runs solutions (Browse, Find, Preview,
/// scripts) on a File4Base server and never designs them: no Layout mode, no
/// File > Manage, no local server, Docker or desktop update.
///
/// It reads the operating system, not Flutter's target platform: Flutter
/// tests run as Android by default, and the Web Client on a tablet is not the
/// app. The Web Client is never mobile here.
bool get isMobileApp => debugMobileAppOverride ?? platform.isMobileOperatingSystem;
