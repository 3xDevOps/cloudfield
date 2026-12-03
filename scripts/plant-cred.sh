#!/bin/sh
# Plants a made-up gh login (not a real token) in the test member's home on the private server.
set -e
home=$1/data/homes/$2
owner=$(sudo stat -c %u:%g "$home")
sudo mkdir -p "$home/.config/gh"
printf 'github.com:\n    oauth_token: made-up-proof-credential-not-a-github-token\n    user: octocat\n    git_protocol: https\n' | sudo tee "$home/.config/gh/hosts.yml" >/dev/null
sudo chmod 600 "$home/.config/gh/hosts.yml"
sudo chown -R "$owner" "$home/.config"
echo "planted $home/.config/gh/hosts.yml (owner $owner):"
sudo cat "$home/.config/gh/hosts.yml"
