// Module augmentation — adds Collective-specific properties to FastifyRequest.
// Import this file as a side effect in any file that needs the extended request type:
//   import "./fastify-types.js";
//
// The `export {}` makes this a module so declare module blocks below are
// proper augmentations (not ambient module declarations).
export {};

declare module "fastify/types/request" {
  interface FastifyRequest {
    partnerId: string;
    collectiveSlug: string;
    rawToken: string;
    username: string;
  }
}

declare module "fastify" {
  interface FastifyRequest {
    partnerId: string;
    collectiveSlug: string;
    rawToken: string;
    username: string;
  }
}
