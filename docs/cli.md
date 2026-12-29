# nebla CLI

This guide moved to <https://nebla.dev/docs/cli>.

`nebla server create`, `server rebuild` and `snapshot restore` print a root password
once when the server has no SSH key and its user data sets up no login. You change it
at first login. With `-o json` or `-o yaml` it is in `root_password`.
