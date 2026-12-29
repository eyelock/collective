// Ids that go into a request path to another service.

// Every id the platform issues is a UUID. No version or variant bits are
// required: the database accepts any 8-4-4-4-12 hex value.
const ID_PATTERN =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export class InvalidIdError extends Error {}

// pathId returns value when it is a well-formed id and throws otherwise. Call
// it on every id before putting it into a request path.
export function pathId(name: string, value: unknown): string {
  if (typeof value !== "string" || !ID_PATTERN.test(value)) {
    throw new InvalidIdError(`invalid ${name}: expected a UUID`);
  }
  return value;
}
