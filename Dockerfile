FROM alpine AS build-env
RUN apk add --update --no-cache mailcap
RUN mkdir /perses
RUN mkdir /plugins
# Pre-fetch the CUE modules the plugin schemas depend on (e.g. ClickHouse 0.7.0-beta.3), so Perses can load them without internet access.
COPY --from=cuelang/cue:0.16.1 /usr/bin/cue /usr/bin/cue
COPY plugins-archive/ /tmp/plugins-archive/
RUN mkdir /cue-cache && for a in /tmp/plugins-archive/*.tar.gz; do \
      d=/tmp/plugins/$(basename "$a" .tar.gz); mkdir -p "$d" && tar xzf "$a" -C "$d" && \
      if grep -qs deps "$d/cue.mod/module.cue"; then (cd "$d" && CUE_CACHE_DIR=/cue-cache cue mod tidy) || exit 1; fi; \
    done && chmod -R u+w /cue-cache

FROM gcr.io/distroless/static-debian12:nonroot
ARG TARGETPLATFORM
LABEL maintainer="The Perses Authors <perses-team@googlegroups.com>"

COPY                                           ${TARGETPLATFORM}/perses                       /bin/perses
COPY                                           ${TARGETPLATFORM}/percli                       /bin/percli
COPY                                           LICENSE                                        /LICENSE
COPY                                           plugins-archive/                               /etc/perses/plugins-archive/
COPY                                           docs/examples/config.docker.yaml               /etc/perses/config.yaml
COPY --from=build-env --chown=nonroot:nonroot /perses                                         /perses
COPY --from=build-env --chown=nonroot:nonroot /plugins                                        /etc/perses/plugins
COPY --from=build-env                         /etc/mime.types                                 /etc/mime.types
COPY --from=build-env --chown=nonroot:nonroot /cue-cache                                      /etc/perses/cue-cache
ENV        CUE_CACHE_DIR=/etc/perses/cue-cache

WORKDIR /perses

EXPOSE     8080
VOLUME     ["/perses"]
ENTRYPOINT [ "/bin/perses" ]
CMD        ["--config=/etc/perses/config.yaml", \
            "--log.level=error"]
