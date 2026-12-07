| Operation | Fault | Points (ms after the call was sent) | Pass | Answer after reconnect | Primary did after |
| --- | --- | --- | --- | --- | --- |
| create | cut | 0, 3, 6, 9, 12, 14 | 6/6 | done (repeat) ×6 | nothing ×6 |
| create | kill | 0, 2, 4, 6, 8, 10 | 6/6 | interrupted (repeat) ×6 | destroy again, create again ×6 |
| boot | cut | 13, 127, 253, 380, 507, 621 | 6/6 | done (repeat) ×5; done ×1 | nothing ×6 |
| boot | kill | 12, 119, 239, 358, 477, 585 | 6/6 | interrupted (repeat) ×6 | boot again ×6 |
| save | cut | 103, 1027, 2055, 3082, 4110, 5035 | 6/6 | done (repeat) ×6 | nothing ×6 |
| save | kill | 87, 873, 1746, 2618, 3491, 4277 | 6/6 | interrupted (repeat) ×6 | save again ×6 |
| restore | cut | 3, 35, 70, 105, 140, 171 | 6/6 | done (repeat) ×5; done ×1 | nothing ×6 |
| restore | kill | 3, 30, 60, 90, 120, 147 | 6/6 | interrupted (repeat) ×6 | restore again ×6 |

Restore: the record sampled every 2 ms (first three runs that returned samples):
  0.1ms booted=true exited=true saved=true resumed=false -> 141.5ms booted=true exited=false saved=true resumed=true -> 158.8ms booted=true exited=false saved=false resumed=false
  0.1ms booted=true exited=true saved=true resumed=false -> 147.5ms booted=true exited=false saved=true resumed=true -> 164.3ms booted=true exited=false saved=false resumed=false
  0.1ms booted=true exited=true saved=true resumed=false -> 136.5ms booted=true exited=false saved=true resumed=true -> 179.2ms booted=true exited=false saved=false resumed=false
