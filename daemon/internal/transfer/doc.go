// SPDX-License-Identifier: GPL-3.0-or-later

// Package transfer moves file content between friends: the upload server
// answers hash-list and chunk requests from our own index, and the
// download manager queues downloads, fetches and verifies chunks into part
// files, resumes them after restarts and moves finished files into place.
package transfer
