# Services

Journeys: `every-service`, `every-service-in-trouble`, `codex-program-says-no`, `service-trouble`, `two-sources-one-number`, `openai-api-money`, `announced-reset`.

`every-service` signs in to each service alone and then to all on one computer, and looks for the invented numbers. `every-service-in-trouble` lets each fail, ask for an hour of quiet, and come back. During that hour no request may go out, however often the person asks.

A new service needs its answer in `services.py` (`SERVICES`): how a login looks on the disk, the recorded shape of the answer with invented values, and the numbers a person must see. It then takes part in both journeys. Take the shape from the service's documentation or from a recorded answer with all values replaced. Never put a real token, account or address in this folder.

Balances that a browser saved and readings that Clawmeter asked for are different things: a wait stops the question, not the display of what is already here.
