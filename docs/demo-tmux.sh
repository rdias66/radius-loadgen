#!/bin/sh
# Opens the split terminal that docs/demo.tape records.
set -eu
cat >/tmp/bashrc <<'RC'
export PATH=/vhs/dist/demo:$PATH
cd /vhs/dist/demo
PS1='\[\e[35m\]>\[\e[0m\] '
PS2='    '
PS0='$(date +%s%1N >/tmp/started)'
# When the command ends, stop the timer and make room for the report.
finish() {
  [ -f /tmp/started ] && [ ! -f /tmp/ended ] || return
  date +%s%1N >/tmp/ended
  tmux resize-pane -t demo.1 -y 24
}
PROMPT_COMMAND=finish
RC
cat >/tmp/tmux.conf <<'CONF'
set -g default-terminal "tmux-256color"
set -g status-interval 1
set -g status-style "bg=default,fg=white"
set -g status-left ""
set -g window-status-current-format ""
set -g status-right-length 60
set -g status-right "#[fg=green,bold]#(sh /vhs/docs/demo-timer.sh)"
set -g pane-border-status top
set -g pane-border-style "fg=brightblack"
set -g pane-active-border-style "fg=brightblack"
set -g pane-border-format " #[fg=white]#{pane_title} "
CONF
tmux -f /tmp/tmux.conf new-session -d -s demo 'sh /vhs/docs/demo-events.sh'
tmux select-pane -t demo -T 'FreeRADIUS events'
tmux split-window -t demo -l 4 'bash --rcfile /tmp/bashrc -i'
tmux select-pane -t demo -T 'radius-loadgen'
exec tmux attach -t demo
