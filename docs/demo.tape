# The run shown at the top of the README. Record it with: sh docs/record-demo.sh
Output docs/demo.gif
Output dist/demo/demo.mp4

Set Shell bash
Set FontSize 18
Set Width 1100
Set Height 1000
Set Framerate 15
Set Padding 20
Set TypingSpeed 15ms

Hide
Type "clear && sh /vhs/docs/demo-tmux.sh"
Enter
Sleep 2s
Show

Type "loadgen --host freeradius --users-file users.csv --rps 50 --ramp 2s --duration 10s \"
Enter
Type "--bad-auth-rate 0.05 --session-duration 3s --log-level warn"
Sleep 500ms
Enter
Sleep 16s
