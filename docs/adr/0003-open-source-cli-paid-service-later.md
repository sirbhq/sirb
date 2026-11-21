# The CLI is open source (Apache-2.0); revenue comes from referrals now and a paid service later

pods holds users' Agent CLI tokens, SSH keys and cloud credentials, so trust beats code secrecy: the CLI is Apache-2.0. Near-term revenue is openly shown referral links when a user connects a cloud provider; long-term revenue is a paid service a fork can't easily copy (Managed Machines, team features, remote access relay). Closed source was rejected because a credential-holding tool from an unknown vendor won't win adoption against herdr's open runtime.

## Consequences

- Each user brings their own Provider Logins and cloud accounts; pods never pools or shares them.
- Referral links are always visible to the user, never hidden or injected.
