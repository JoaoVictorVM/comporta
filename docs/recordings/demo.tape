# The README recording of `comporta demo`. Regenerate it with
# `task demo-recordings`; `task demo-recordings-check` renders it in a
# temporary directory and fails if any line of the script never appears.
# Every Wait below is a proof: the recording ends only after the milestone
# was printed, never after a fixed delay.

Output docs/assets/demo.gif

Require comporta

Set Shell "bash"
Set FontSize 16
Set Width 1280
Set Height 520
Set Padding 20
Set TypingSpeed 50ms
Set Framerate 12
Set PlaybackSpeed 4.0

Type "comporta demo"
Sleep 500ms
Enter

Wait+Line@20s /Demo running\. Open http:\/\/localhost:8081/
Wait+Line@30s /\[demo\] steady traffic ready: 40 users active/
Wait+Line@30s /\[demo\] per-user limit blocked a request/
Wait+Line@30s /\[demo\] daily budget selected a downgrade/
Wait+Line@30s /\[demo\] agent loop was cut/
Wait+Line@45s /\[demo\] provider outage triggered fallback/
Wait+Line@90s /\[demo\] simulation complete; panel remains available\. Ctrl\+C to stop\./
Sleep 2s

Ctrl+C
Sleep 3s
