| Operation | Fault | Points (ms after the call was sent) | Pass | Answer after reconnect | Primary did after |
| --- | --- | --- | --- | --- | --- |
| create | cut | 27, 272, 544, 816, 1088, 1333 | 6/6 | done (repeat) ×1; done ×5 | nothing ×6 |
| create | kill | 0, 2, 4, 7, 9, 11 | 6/6 | interrupted (repeat) ×6 | destroy again, create again ×6 |
| boot | cut | 13, 133, 266, 399, 532, 652 | 6/6 | done (repeat) ×6 | nothing ×6 |
| boot | kill | 28, 282, 564, 845, 1127, 1381 | 6/6 | interrupted (repeat) ×5; done ×1 | nothing ×5; boot again ×1 |
| save | cut | 96, 961, 1923, 2884, 3845, 4711 | 6/6 | done (repeat) ×6 | nothing ×6 |
| save | kill | 88, 883, 1767, 2650, 3533, 4328 | 6/6 | interrupted (repeat) ×6 | save again ×5; nothing ×1 |
| restore | cut | 4, 36, 71, 107, 143, 175 | 6/6 | done (repeat) ×6 | nothing ×6 |
| restore | kill | 7, 73, 145, 218, 291, 356 | 4/6 | interrupted (repeat) ×3; done ×3 | restore again ×3; nothing ×3 |
problem: restore kill: memory not the saved one: "" exit -1 guest: spawn exec-54f71f85c7f73383: rpc error: code = Unavailable desc = error reading from server: EOF
problem: restore kill: memory not the saved one: "" exit -1 guest: spawn exec-f25fcd9e1c213e0e: rpc error: code = Unavailable desc = error reading from server: EOF

Restore: the record sampled every 2 ms (first three runs that returned samples):
  0.1ms booted=true exited=true saved=true resumed=false -> 141.4ms booted=true exited=false saved=true resumed=true -> 161.1ms booted=true exited=false saved=false resumed=false
  0.1ms booted=true exited=true saved=true resumed=false -> 429.7ms booted=true exited=false saved=true resumed=true -> 452.7ms booted=true exited=false saved=false resumed=false
  0.1ms booted=true exited=true saved=true resumed=false -> 139.6ms booted=true exited=false saved=true resumed=true -> 180.0ms booted=true exited=false saved=false resumed=false
