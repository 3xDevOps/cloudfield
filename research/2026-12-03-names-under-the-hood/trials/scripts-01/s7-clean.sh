#!/bin/sh
set -u
systemctl --user -M trial@ disable --now trial-old.service
systemctl --user -M trial@ disable trial-new.service
rm /home/trial/.config/systemd/user/trial-old.service
rm /home/trial/.config/systemd/user/trial-new.service
systemctl --user -M trial@ daemon-reload
loginctl disable-linger trial
