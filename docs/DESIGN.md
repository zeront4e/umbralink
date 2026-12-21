# Intro

> **Historical note:** this document is the original product intent. The
> implementation has evolved: the default build is a single unified binary
> (server + console client + GUI), IPs are drawn from a configurable
> `server.subnet` (default `127.0.42.0/24`, so the example `127.0.0.x`
> addresses are illustrative only), an unregistered but validly-signed key is
> not dropped but recorded as a join request for web-UI approval, and the
> server ships an admin web UI plus in-process Let's Encrypt. For the current
> behavior see `README.md` and `AGENTS.md`.
>
> Identities are **hybrid post-quantum** (composite Ed25519 + ML-DSA-65) and
> traffic **between clients is end-to-end encrypted** (a per-peer-pair TLS 1.3
> pairing handshake followed by symmetric AEAD records): the relay sees only
> ciphertext and the routing header. Services **hosted by the server itself**
> remain visible to the server, which is their endpoint.

This project contains a simple cross-platform Go application. The application can either run in server-mode (no GUI, has just a CLI) or in client-mode (has an UI, based on https://github.com/fyne-io/fyne). Multiple clients can connect to the server to reach each other. The entire communication between clients and the server happens via WebTransport (https://github.com/quic-go/webtransport-go is used).

The core-idea: We have clients (e.g. A and B that connect to a server Z). Each client has its own local(!) IP address starting with the IP 127.0.0.2 (can also be represented as a DNS-record entry (A-record with an IP from the 127.0.0.1/8-range)). For instance: A: (A-record a.tunnel.domain.com -> 127.0.0.2), B: (A-record b.tunnel.domain.com -> 127.0.0.3), Z: (A-record z.tunnel.domain.com -> 127.0.42.1) . Each client AND also the server can provide services to each other, if the server Z allows that through its configuration. For instance: A HTTP-server runs on 127.0.0.1:80 on the server (Z) via TCP (WETHER TO USE TCP OR UDP MUST BE CONFIGURED PER CLIENT/PORT!). The clients A and B should be able to interact with that server by interacting with a LOCAL loopback IP and the correct port! For instance, if A wants to access the HTTP-server running on Z, the user of A would connect via 127.0.42.1:80 (the local port created by the local client, which forwards the data coming in on 127.0.42.1:80 to Z via the public IP address of the server (can also be represented with DNS e.g. with an A-record for z.server.domain.com pointing at 192.168.1.78)).

# Server

The server is exposed to the internet (e.g. by a configured port-forwarding in a router). For testing, it should run on localhost. An alternative is to use a self-signed TLS certificate. The certificate should be auto-generated when the user sets a flag/switch at the start. For production, the server can obtain and renew its own **Let's Encrypt** certificate in-process (ACME, HTTP-01, via `server.tls.acme-domain`) so clients rely on normal system trust — no reverse proxy (a WebTransport/QUIC proxy would not help) and no pinning needed.

## Configuration

All server-settings must be inside a "configuration.yml" that the server-admin configures.

## Client-Authentication

Each client is configured inside the configuration file. Each client has a name (the unique client-ID that can also be used inside the configuration), an optional description, and a unique local IP-address (e.g. 127.0.0.2 for the mentioned example client "A").

Each client must authenticate itself when connecting to the server. The connection itself is already protected via TLS (in production for a non-localhost-only setup) but it is important to identify each individual client and make sure it is permitted to interact with the server and/or related clients and services.

To achieve this, the admin MUST configure the public key of a client, since each client must have a valid cryptographic key to authenticate. If a client is NOT able to authenticate, the connection is immediately terminated! The cryptographic key expires after a configurable amount of time (server-settings).

Clients can be added by a cli-command (that appends entries to the configuration.yml-clients-section) OR by adding the entry manually (cumbersome, but possible). Notice that the server MUST be able to reload the config at runtime so that clients can be removed or added (the server MUST ensure that the provided config is actually valid, otherwise it rejects to load it).

## Services

A connected client can expose a service to other clients and the server can also expose services to clients. Important: Each service MUST have a name, an optional image/icon, an optional description, the information which ports are exposed and which port uses which protocol (e.g. 80 -> TCP, 8475 -> UDP), and ALSO which client has access to the service (the admin can either allow unrestricted access to the server OR allow certain clients only that are explicitly listed). All service configuration is stored inside the "configuration.yml".

# Client

The client should run on Windows, Linux and Android. The client UI should be kept really simple but look modern and appealing! 

## Client usage (desired workflow)

The client creates a cryptographic key at the startup, if not present or if the user requests a new keypair. The keypair MUST be protected by default (e.g. with a password on a desktop-pc) or with the native authentication-mechanism of the device (e.g. via the authentication-mechanism on Android).

The user must be able to manage servers to connect to by entering a host (domain-name or an IP-address) and a port (if no port is set, the default port is used). A name, an optional image and an optional description. The client-user can either enter a QR-code (that contains the connection-settings, e.g. via a camera (if supported)) or an image-upload. Once the user selects a server, the client connects to the server and listens for incoming connections on the relevant localhost IP-addresses. The client receives the information which interfaces to use and which ports to bind to (the local bindings represent ALL services that run on a remote client OR the remote server) from the server. This happens after the initial authentication. For instance, if a HTTP-server runs on 127.0.0.1:80 on the server Z (see the example above) AND the client is allowed to connect to it, the client should listen for incoming HTTP connections on 127.0.42.1:80 (this could be also resolved if the user enters "z.tunnel.domain.com:80" on the device where the client runs).

The UI should list all available services per client and for the server inside a list with a status if the service is reachable (can also be checked/communicated by the server, optional).
