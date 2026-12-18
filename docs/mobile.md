# File4Base Mobile

File4Base Mobile is the Flutter client (`client/`) built for Android and iOS/iPadOS phones and tablets. FileMaker Go stands next to FileMaker Pro; File4Base Mobile stands next to the File4Base desktop app in the same way. It runs solutions that live on a File4Base server, and it never designs them.

## What it does

- **Opens a solution on a server.** It never opens a local `.f4p` file and never creates a database. Server addresses that worked are saved: the sign-in dialog lists the last ten, each with the database last opened there, as FileMaker Go's Hosts list. A saved address can be removed from the list.
- **Supported modes:**
  - Browse, Find and Preview;
  - scripts and their triggers;
  - printing and saving records as PDF;
  - the solution's custom menus.
- **Left out, because they are desktop work:**
  - Layout mode;
  - File > Manage;
  - the Insert, Format, Tools and Server Tools menus;
  - Quit.
- **Layouts:** a layout is scaled down to the width of the screen and is never enlarged. Pinch to zoom in, and drag to move around.
- **Phones:** on a phone (narrower than 600 logical pixels), the layout menu is a strip above the layout. On a tablet it is the column beside the layout. Toolbars that do not fit scroll sideways.

The app detects that it is the mobile app from the operating system (`lib/core/platform/app_platform.dart`). The Web Client opened on a tablet is not the mobile app.

## Icons

The mobile app uses the desktop app's icon, `client/macos/Runner/Assets.xcassets/AppIcon.appiconset/app_icon_1024.png` (the web client's too). `scripts/mobile_icons.py` derives the mobile icons from it, so run it again after changing that icon (it needs Pillow):

- **iOS / iPadOS:** square, opaque icons with the artwork on the icon's background colour. iOS rounds the corners itself.
- **Android:** a legacy launcher icon at each density, which keeps the desktop icon's rounded square. Android 8 and later get an adaptive icon: the artwork on the background colour (`@color/ic_launcher_background`), inside the safe zone the launcher masks to its own shape.

## Connecting to a server

- **Automatic discovery & domain pointers:**
  - On first launch with no saved server, the mobile app scans `file4base.local` and `file4base` on the local network (in addition to `127.0.0.1:8080`).
  - Users can enter a bare domain (`example.com`) or email-style identifier (`user@example.com`) instead of a full URL and port: the app resolves `https://<domain>/.well-known/file4base.json`, `_file4base._tcp.<domain>` DNS `SRV`/`TXT` records, or `https://file4base.<domain>` automatically. See [Server Discovery & DNS Resolution](specs/server_discovery.md).
- **HTTPS is required in production.** Use HTTPS with a certificate the device trusts:
  - iOS (App Transport Security) and Android refuse plain HTTP to a server on the network by default;
  - the self-signed certificate of the Web Client's `:3443` port is not trusted.
- **Server address while testing:**
  - The iOS simulator reaches the Mac's own server at `http://127.0.0.1:8080`.
  - The Android emulator reaches it at `http://10.0.2.2:8080`.
  - A real device on the same network uses the Mac's network address (or `file4base.local` when mDNS/LAN DNS is configured).

## Building

You need Flutter, plus:
- **Android:** the Android SDK and Java 17.
- **iOS:** full Xcode with an iOS simulator runtime, and CocoaPods.

```bash
cd client
flutter build apk --release --split-per-abi   # one APK per CPU (arm64-v8a for most devices)
flutter build appbundle --release             # the .aab Google Play takes
flutter build ios --release --no-codesign     # checks the iOS build; signing below
flutter build ios --simulator --debug         # for the simulator
```

On every change to `client/`, CI (`.github/workflows/mobile.yml`) builds the APKs and the App Bundle on Linux and an unsigned iOS app on macOS. They are kept as the run's artifacts, never as release assets.

Notes on the iOS project:
- Its deployment target is iOS 15.0, the oldest the iOS 27 SDK accepts.
- Build with Flutter 3.50 or later, as CI does: with Xcode 27, Flutter 3.44 fails simulator and universal macOS builds (its `lipo -verify_arch arm64 x86_64` call is refused).

## Signing for the stores

### Google Play

1. Create an upload keystore, once. Keep it, and its passwords, out of the repository and in your backups:
   ```bash
   keytool -genkeypair -v -keystore file4base-upload.jks -storetype PKCS12 \
     -keyalg RSA -keysize 2048 -validity 10000 -alias upload
   ```
2. **Local builds:** create `client/android/key.properties` (git ignores it):
   ```properties
   storeFile=/absolute/path/to/file4base-upload.jks
   storePassword=...
   keyAlias=upload
   keyPassword=...
   ```
   `flutter build appbundle --release` then signs with it. Without the file, a release build is signed with the debug key, which installs for testing but Google Play refuses.
3. **CI:** set four repository secrets:
   - `ANDROID_KEYSTORE_BASE64` (the output of `base64 -i file4base-upload.jks`);
   - `ANDROID_KEYSTORE_PASSWORD`;
   - `ANDROID_KEY_ALIAS`;
   - `ANDROID_KEY_PASSWORD`.

   With these, `mobile.yml` signs with the upload key. Pull requests from forks get no secrets and keep the debug key.
4. In the Play Console:
   - create the app `com.file4base.mobile`;
   - enrol in Play App Signing;
   - upload the `.aab`.

### App Store

1. An Apple Developer Program membership (99 USD a year) gives a team ID.
2. Open `client/ios/Runner.xcworkspace` in Xcode. On the Runner target, under Signing & Capabilities, choose the team. Keep the bundle identifier `com.file4base.mobile`.
3. Then run `flutter build ipa --release` and upload the `.ipa` with Xcode's Organizer or Transporter.

Signing in CI needs the distribution certificate and provisioning profile as secrets. That is not set up yet: CI checks that the unsigned build compiles.

## Testing on a simulator against a real solution

`client/integration_test/mobile_tour_test.dart` drives the app on a simulator or emulator:
1. it signs in to a server;
2. it shows each layout you name;
3. at each step, it prints `F4B_SHOT <name>`.

`scripts/mobile_tour.sh` runs it and saves a screenshot at each marker. Values are passed as `--dart-define`s, so no account is stored in the repository:

```bash
scripts/mobile_tour.sh <simulator-udid | emulator-serial> /tmp/shots \
  F4B_SERVER=http://127.0.0.1:8090 F4B_DATABASE=<database> \
  F4B_USER=<account> F4B_PASSWORD=<password> F4B_LAYOUTS=Customers,Orders
```

The tour needs a server to talk to. A good one is a throwaway server with the Data API conformance suite's reference file migrated into it (`server/testdata/dataapi/reference`). Without `F4B_SERVER`, the tour is skipped.
