const curve = "nistp256";
const algorithm = `ecdsa-sha2-${curve}`;

export async function generateSSHKey() {
  const subtle = globalThis.crypto.subtle;
  const keyPair = await subtle.generateKey({ name: "ECDSA", namedCurve: "P-256" }, true, ["sign", "verify"]);
  const [point, privateKey] = await Promise.all([
    subtle.exportKey("raw", keyPair.publicKey),
    subtle.exportKey("pkcs8", keyPair.privateKey),
  ]);

  const encoder = new TextEncoder();
  const fields = [encoder.encode(algorithm), encoder.encode(curve), new Uint8Array(point)];
  const publicKey = new Uint8Array(fields.reduce((size, field) => size + 4 + field.length, 0));
  const view = new DataView(publicKey.buffer);
  let offset = 0;
  for (const field of fields) {
    view.setUint32(offset, field.length);
    publicKey.set(field, offset + 4);
    offset += 4 + field.length;
  }

  const pemBody = base64(new Uint8Array(privateKey)).replace(/.{64}(?=.)/g, "$&\n");
  return {
    publicKey: `${algorithm} ${base64(publicKey)}`,
    privateKey: `-----BEGIN PRIVATE KEY-----\n${pemBody}\n-----END PRIVATE KEY-----\n`,
  };
}

function base64(bytes: Uint8Array) {
  return btoa(String.fromCharCode(...bytes));
}
