<!-- audience: user -->
# Connecting an S3 bucket

A Store can live in **your own S3-compatible bucket** — MinIO, Hetzner Object
Storage, Backblaze B2, or AWS S3. Files stay in your bucket; the Collective
brokers access and never keeps a copy. The secret key is stored encrypted and
never shown again after you save it.

## 1. What you need from your provider

- The **S3 API endpoint URL** — e.g. `https://s3.eu-central-1.amazonaws.com`,
  `https://fsn1.your-objectstorage.com` (Hetzner), or `http://localhost:9000`
  for a local MinIO.
- An **access key + secret key** whose policy allows, on your chosen bucket:
  listing the bucket, reading objects, and — if you want to upload through the
  platform — writing and deleting objects. (In AWS terms: `s3:ListBucket`,
  `s3:GetObject`, `s3:PutObject`, `s3:DeleteObject`.)
- A **bucket** (and optionally a key prefix if you want the platform confined
  to a folder).

## 2. Register the integration

**Spines → Credentials → Add a credential**, with the type **S3**:

- **Display name** — e.g. *"My Hetzner bucket"*.
- **Endpoint URL**, **Access key**, **Secret key**.
- **Default bucket** (optional — each store can override it).
- **Region** (optional — the default works for MinIO and most providers).

![The Add a credential form with type S3: endpoint URL, access key, secret key, default bucket and region](images/s3-store-setup-add-credential.png)

## 3. Create the store and verify

**Spines → Store** tab → **Create a store** → *S3 bucket* backend → pick your integration (and a
bucket/prefix if you didn't set defaults).

![The Create a store form with the S3 bucket backend, a credential picker, bucket and prefix](images/s3-store-setup-new-store.png)

Opening the store lists the bucket's objects live — that listing is your
proof the credentials and policy are right. Upload a small file through the
store page and check it appears in your bucket (under the prefix, if set);
delete it from the store and it's gone from the bucket too. Items are capped
at 25 MB each.

If the listing errors: the endpoint URL is wrong (most common with
non-AWS providers — use the provider's S3 API endpoint, not its web console
URL), or the key's policy is missing one of the permissions above.

## Sharing

Like any store, a bucket-backed store can be attached to your agents, skills,
asks, projects, reviews, and consultancies — the people on the other side read
through the platform with the access you granted, never with your keys.
