FROM rust:1.86-bookworm AS build
WORKDIR /src
COPY Cargo.toml Cargo.lock ./
COPY src ./src
RUN cargo build --locked --release && cp target/release/applog /applog

FROM debian:bookworm-slim
COPY --from=build /applog /usr/local/bin/applog
CMD ["applog"]
