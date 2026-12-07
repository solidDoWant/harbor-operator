# The operator image. `make build-images` cross-compiles the binary for each
# platform into build/images/<arch>/ first, so the image needs no Go toolchain.
# The final image has only the binary and the CA certificates (copied from a
# build stage) so that TLS to a Harbor with a public certificate works.
FROM mirror.gcr.io/library/alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc AS certs

FROM scratch
ARG TARGETARCH
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY build/images/${TARGETARCH}/harbor-operator /harbor-operator
USER 65532:65532
ENTRYPOINT ["/harbor-operator"]
