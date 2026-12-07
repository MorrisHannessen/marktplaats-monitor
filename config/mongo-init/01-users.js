// Runs once, when the mongo-data volume is empty. Creates the two users of the
// monitor database; neither can reach another database.
//
// monitor_migrate is used only by the one-shot migrate service. It sets up the
// collections, validators and indexes (dbAdmin) and may change documents for
// data migrations (readWrite).
//
// monitor_app is used by the app. It can read, insert and update the product
// collections, but not delete documents or change collections; the TTL index
// removes old searches on the server. It may only read schema_info, to check
// that migrate has set up the collections for its version.
const monitor = db.getSiblingDB("monitor");
monitor.createRole({
  role: "productsWriter",
  privileges: [
    ...["listings", "sellers", "searches"].map((collection) => ({
      resource: { db: "monitor", collection },
      actions: ["find", "insert", "update"],
    })),
    { resource: { db: "monitor", collection: "schema_info" }, actions: ["find"] },
  ],
  roles: [],
});
monitor.createUser({
  user: "monitor_migrate",
  pwd: process.env.MONGO_MIGRATE_PASSWORD,
  roles: [
    { role: "readWrite", db: "monitor" },
    { role: "dbAdmin", db: "monitor" },
  ],
});
monitor.createUser({
  user: "monitor_app",
  pwd: process.env.MONGO_APP_PASSWORD,
  roles: [{ role: "productsWriter", db: "monitor" }],
});
