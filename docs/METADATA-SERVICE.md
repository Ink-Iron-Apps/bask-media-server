# The metadata service

A server with no TMDB key of its own can get posters, summaries, casts and
ratings through a small service Bask runs. It asks The Movie Database once,
remembers the answer, and gives the same one to every server that asks.

It is a Worker of its own in `cloud/metadata`, with a database of its own. The
account service knows who has an account and nothing about anybody's library,
and keeping the two apart is what keeps that true.

## What it is sent

The title and year of what is in a library, and the TMDB numbers those turn
into. Only with the setting on, and only when the server has no key.

With them comes the server's id and its secret from the account service, which
is asked whether they are good. The answer is remembered for ten minutes under
a hash. Neither is written down, and nothing in the database says who asked for
what.

A title nothing was found for is likely to be a file name rather than a film,
and is forgotten within a week or so.

## What it answers

The paths a media server needs, spelt as TMDB spells them, and no others. It is
not a way to use TMDB without a key.

Pictures are fetched from TMDB's own image servers, as they are with a key.

## Six months

TMDB lets an answer be kept for six months.

| Age | What happens |
| --- | --- |
| Up to 30 days | Given as it is |
| 30 to 150 days | Given, and asked for again behind it |
| 150 days | Asked for again by an hourly pass if anybody wanted it in the last 120 days, and deleted if not |
| 180 days | Never given and always deleted, whatever else has gone wrong |

## Running it

```bash
cd cloud/metadata
npm install
npx cf d1 create bask-metadata
npx cf deploy --dry-run
```

The schema is `schema.sql`, applied once. `TMDB_KEY` is a Worker secret, a v3
key or a v4 read token. `SERVERS` in the configuration limits the service to
the servers it names. **It stays limited until TMDB has agreed in writing to
other people's servers using it**, because its terms for a free key do not
clearly cover answering for them.
