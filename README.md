# Go, Schedule!

A minimal, high-performance, serverless class scheduler for students, with a backend written entirely in Go and data stored in MongoDB Atlas.

**https://go-schedule-six.vercel.app**

Register, build your Monday–Friday schedule, and remove classes when plans change.

![Weekly class schedule](docs/screenshot.png)

## Performance

| Metric | Value |
| --- | --- |
| Page load, server time (warm) | 2–8 ms |
| Adding or removing a class, server time (warm) | 7–20 ms |
| Memory footprint | 34–39 MB |
| Compressed page size | under 3 kB |

Server times and memory come from Vercel's request logs. Network latency is not included.

## How it works

A single serverless function on Vercel handles every request and renders the page with `html/template`. There is no web framework, frontend framework or build step.

- **Stateless by design.** Sessions and schedules live in MongoDB, so any instance can serve any request and Vercel can add or remove instances with traffic.
- **One document per user.** Classes are embedded in the user document, so loading a schedule takes a single lookup with no joins.
- **Atomic conflict check.** Classes that overlap are rejected in the same update that would add them, so concurrent requests can't create a conflict.
- **Connection reuse.** Warm invocations share one MongoDB client and its connection pool.
- **Embedded template.** The HTML is compiled into the binary and parsed once at startup.
- **Secure sessions.** Passwords are hashed with bcrypt, and only hashes of the random session tokens are stored.

## Deploying to Vercel

1. Create a MongoDB Atlas cluster and allow access from any IP address, since Vercel functions don't have a fixed one.
2. Fork this repository and import it into Vercel.
3. Add your connection string as an environment variable named `MONGODB_URI`, then deploy.

The deployment is configured in `vercel.json`:

```json
{
  "rewrites": [
    { "source": "/(.*)", "destination": "/api/index" }
  ],
  "regions": ["fra1"]
}
```

- `rewrites` sends every path to the Go function. Leave it as it is.
- `regions` sets where the function runs, currently Frankfurt (`fra1`). Change it to the [Vercel region](https://vercel.com/docs/regions) closest to your database, because every database query travels between the two.

## Running locally

With the [Vercel CLI](https://vercel.com/docs/cli) installed, put your connection string in a `.env` file and run `vercel dev`:

```
MONGODB_URI=<your connection string>
```

## License

[MIT](LICENSE)
