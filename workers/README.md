# Retained Upstream Services

These account, crash-report and forum implementations originate from Reasonix.
They remain available as source and tests, but are not AIP product deployment
targets. Their inherited configuration refers to upstream domains and databases.

AIP's GitHub workflows no longer deploy these three services or synchronize
their email and alert secrets. This does not remove any existing cloud resources,
disable a running service, or change the AIP model, tools, local diagnostics,
attachments, task recovery, verification or delivery implementations.

Do not run the inherited deployment commands against upstream resources. A future
AIP-hosted service needs an explicit deployment decision and independently owned
configuration; it should not silently reactivate the upstream automation.
