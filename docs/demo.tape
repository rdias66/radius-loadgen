# The run shown at the top of the README. Record it with: sh docs/record-demo.sh
Output docs/demo.gif

Set Shell bash
Set FontSize 20
Set Width 1100
Set Height 700
Set Framerate 15
Set Padding 24

Hide
Type "export PATH=/vhs/dist/demo:$PATH && cd /vhs/dist/demo && clear"
Enter
Show

Type "loadgen --host freeradius --users-file users.csv --rps 100 --ramp 5s --duration 10s --log-level warn"
Sleep 1s
Enter
Sleep 18s
