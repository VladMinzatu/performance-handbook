# Builds the server with one cargo profile, picked by the PROFILE build arg:
#   dev                cargo build            -> target/debug/
#   release            cargo build --release  -> target/release/
#   release-debuginfo  custom profile         -> target/release-debuginfo/
FROM rust:1.86-bookworm AS build
ARG PROFILE=release
WORKDIR /src
COPY Cargo.toml Cargo.lock ./
COPY src ./src
RUN cargo build --locked --profile "${PROFILE}" \
 && dir=$([ "${PROFILE}" = dev ] && echo debug || echo "${PROFILE}") \
 && cp "target/${dir}/server" /server

FROM debian:bookworm-slim
ARG PROFILE=release
ENV BUILD_PROFILE=${PROFILE}
COPY --from=build /server /usr/local/bin/server
CMD ["server"]
