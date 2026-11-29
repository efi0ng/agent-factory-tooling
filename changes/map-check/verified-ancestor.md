MINOR
A card's `verified:` commit must now be an ancestor of HEAD (HEAD itself counts). A commit that exists but was amended or rebased away is refused with "<card>: verified <hash> is not on this branch (not an ancestor of HEAD)"; an unknown hash still gives "is not a commit".
