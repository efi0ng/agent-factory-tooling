MINOR

With `CISTORE_POD_RECORDS` (the folder `pod-pool serve` writes records to) and `CISTORE_POD_RECORDS_FOLDER` (a bucket folder), `cistore serve` stores each pod record every 10 seconds at `FOLDER/<YYYY-MM>/<file name>`, with the last report it holds for the pod, once (an existing key is not overwritten), and deletes the file; a bucket that is down keeps the files and they are tried again, and a last pass runs at SIGTERM. A record of a pod whose pool reason is "gone" but whose report says it was removing itself reads "idle". Set both or neither.
