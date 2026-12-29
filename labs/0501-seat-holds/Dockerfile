FROM golang:1.27.3 AS build
WORKDIR /src
COPY go.mod ./
COPY boxoffice ./boxoffice
COPY loadgen ./loadgen
# CLAIM picks the claim.go to build: yours by default, or the reference
# solution with CLAIM=_solution/claim.go.
ARG CLAIM=boxoffice/claim.go
COPY ${CLAIM} ./boxoffice/claim.go
# go.mod pins every version. tidy only fills in go.sum.
RUN go mod tidy && CGO_ENABLED=0 go build -o /out/boxoffice ./boxoffice && CGO_ENABLED=0 go build -o /out/loadgen ./loadgen

FROM debian:bookworm-slim
COPY --from=build /out/boxoffice /out/loadgen /usr/local/bin/
