# The recorder for docs/demo.gif: VHS plus a split terminal and a JSON reader.
FROM ghcr.io/charmbracelet/vhs:v2.0.1
RUN apt-get update -qq \
  && apt-get install -y -qq --no-install-recommends jq tmux \
  && rm -rf /var/lib/apt/lists/*
