// Wave 3 C7 — channel delivery loop. The adapter framework (the ChannelAdapter
// contract + the concrete email/web/slack adapters + the Registry) lives in the
// ./channels sub-package; the DB-backed persistence
// (fanOutChannelDeliveries, drainDeliveries) lives in channels_store.go.
package main
