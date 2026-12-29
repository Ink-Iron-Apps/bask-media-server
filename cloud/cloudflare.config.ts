import { bindings, defineConfig } from "cf/config";

/**
 * Secret-like files were detected but not read or migrated: .dev.vars. Only `secrets.required` entries are migrated.
 * @see https://developers.cloudflare.com/workers/configuration/secrets/
 */

export default defineConfig({
	worker: {
		name: "bask-cloud",
		compatibilityDate: "2026-09-08",
		entrypoint: "src/index.js",
		limits: {
			cpuMs: 10000,
		},
		observability: {
			enabled: true,
		},
		domains: [
			"account.baskmedia.app",
		],
		env: {
			PUBLIC_ORIGIN: bindings.text("https://account.baskmedia.app"),
			SIGNING_KEY_ID: bindings.text("k1"),
			// `wrangler deploy --var COMMIT:<sha>` has no cf equivalent, so the
			// deploy passes the commit through the environment and the config
			// reads it here. Absent, /health reports "unknown" as it always did.
			COMMIT: bindings.text(process.env.COMMIT ?? ""),
			// Where servers that answer the internet themselves get their names.
			// Nothing happens until the secret DNS_TOKEN is set as well.
			DIRECT_DOMAIN: bindings.text("direct.baskmedia.app"),
			DNS_ZONE: bindings.text("a25edfaef7d44bad72ad5409d9637b7d"),
			// Password reset links. Sending is set up on this subdomain alone, so
			// its strict DMARC policy says nothing about mail from the domain.
			EMAIL: bindings.sendEmail({ allowedSenderAddresses: ["account@mail.baskmedia.app"] }),
			MAIL_FROM: bindings.text("account@mail.baskmedia.app"),
			DB: bindings.d1({
				name: "bask-cloud",
				id: "d8558e03-0cf4-4f9a-80cb-b5541c998231",
			}),
			// cf migrate emitted this as a raw `unsafe:ratelimit` object, which the
			// test pool does not simulate and which skips the first-class helper.
			// Without a working binding the service still runs, which is what lets
			// a test and `cf dev` work; a deployment without it is unprotected.
			RATE_LIMIT: bindings.rateLimit({
				namespace: "1",
				simple: {
					limit: 30,
					period: 60,
				},
			}),
		},
	},
});
