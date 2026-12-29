# Installing LogCreel on macOS

LogCreel runs as a LaunchAgent of your user: started when you log in,
started again if it exits, with your configuration
(`~/.config/logcreel/config.yaml`; without one, the defaults). It listens
on `127.0.0.1:9514` for logs and serves agents at
`http://127.0.0.1:9515/mcp`. Its output goes to
`~/Library/Logs/logcreel.log`.

In the directory this file was unpacked into:

```sh
sudo mkdir -p /usr/local/bin
sudo cp logcreel /usr/local/bin/
sed "s|__HOME__|$HOME|g" com.sopranoworks.logcreel.plist > ~/Library/LaunchAgents/com.sopranoworks.logcreel.plist
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.sopranoworks.logcreel.plist
```

To stop it:

```sh
launchctl bootout gui/$(id -u)/com.sopranoworks.logcreel
```

It starts again at your next login while the plist is in
`~/Library/LaunchAgents/`; move the plist out of there to keep it
stopped.
