#!/bin/sh
set -u
loginctl enable-linger trial
sleep 2
d=/home/trial/.config/systemd/user
mkdir -p "$d"
printf '%s\n' '[Service]' 'ExecStart=/bin/sleep 100000' '[Install]' 'WantedBy=default.target' > "$d/trial-old.service"
printf '%s\n' '[Service]' 'ExecStart=/bin/sleep 100000' '[Install]' 'WantedBy=default.target' 'Alias=trial-old.service' > "$d/trial-new.service"
chown -R trial:trial /home/trial/.config
systemctl --user -M trial@ daemon-reload
echo "daemon-reload exit $?"
systemctl --user -M trial@ enable --now trial-old.service
echo "enable old exit $?"
systemctl --user -M trial@ enable trial-new.service
echo "enable new exit $?"
ls -l "$d" "$d/default.target.wants"
