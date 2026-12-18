# Multi-stage Dockerfile for the File4Base Web Client.
# Stage 1 compiles the Flutter web bundle, stage 2 serves it with Nginx, so
# `docker compose up` works on a clean clone without a local Flutter SDK.

# ---- Stage 1: build the Flutter web bundle ----
# The web bundle is platform independent: build it once on the build host's
# platform and reuse it for every target platform of the Nginx image.
FROM --platform=$BUILDPLATFORM ghcr.io/cirruslabs/flutter:stable AS builder

WORKDIR /app

# Cache pub dependencies
COPY pubspec.yaml pubspec.lock ./
RUN flutter pub get

# Copy sources and build
COPY . .
# --wasm compiles Dart to WebAssembly (WasmGC) instead of JavaScript. Flutter
# emits the JavaScript bundle as well and the bootstrap picks at runtime, so a
# browser without WasmGC still gets a working client.
RUN flutter build web --wasm --release

# ---- Stage 2: Nginx web server serving the compiled bundle ----
FROM nginx:alpine

# Remove default nginx html
RUN rm -rf /usr/share/nginx/html/*

# Copy custom nginx configuration with reverse proxy to server:8080.
# nginx/app.conf holds the location blocks shared by the HTTP and HTTPS server
# blocks; nginx/tls.conf.template becomes the HTTPS listener at container start
# (see docker-entrypoint.d/25-file4base-tls.sh), only when the certificate the
# API persists is readable, so a missing certificate never stops Nginx.
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY nginx/ /etc/nginx/file4base/
COPY docker-entrypoint.d/25-file4base-tls.sh /docker-entrypoint.d/25-file4base-tls.sh
COPY docker-entrypoint.d/26-file4base-client-config.sh /docker-entrypoint.d/26-file4base-client-config.sh
RUN chmod +x /docker-entrypoint.d/25-file4base-tls.sh /docker-entrypoint.d/26-file4base-client-config.sh && : > /etc/nginx/file4base/force-https.conf

# Copy compiled flutter web bundle
COPY --from=builder /app/build/web /usr/share/nginx/html

# Expose ports: HTTP, and HTTPS when a certificate is available
EXPOSE 80 443

HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1/ >/dev/null || exit 1

CMD ["nginx", "-g", "daemon off;"]
