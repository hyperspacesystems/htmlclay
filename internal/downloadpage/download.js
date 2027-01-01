const said = document.getElementById("said");
const runtime = document.getElementById("packer").dataset.runtime;
const page = new URL(new URLSearchParams(location.search).get("page") ?? "/", location.origin);

// Hyperclay Desktop holds the request for a file beside the page while it asks the person about the folder, for up to
// brokerParkMax in internal/server/broker.go. The packer's own reader gives up before that, and the file misses its photos.
const HERE_MS = 140000;
const WEB_MS = 30000;
const read = async (href) => {
  const here = new URL(href).origin === location.origin;
  const answer = await fetch(href, { ...(here ? { credentials: "same-origin", referrer: page.href } : { credentials: "omit" }), signal: AbortSignal.timeout(here ? HERE_MS : WEB_MS) });
  if (answer.status === 404 || answer.status === 410) return { gone: true };
  return answer.ok ? { blob: await answer.blob(), type: answer.headers.get("Content-Type") ?? "" } : null;
};

async function start() {
  if (page.origin !== location.origin) throw new Error("the page is on another address");
  document.getElementById("back").href = page.href;
  const [{ downloadCopy }, { documentName }] = await Promise.all([import(runtime + "src/pack/index.js"), import(runtime + "src/core/download.js")]);
  // Clay-Source asks for the bytes of the file, not the page Hyperclay Desktop shows. Clay-Lines asks for the lines a page made with
  // Claude needs to keep data, which its file gets only with the first data somebody adds.
  const answer = await fetch(page, { cache: "no-store", credentials: "same-origin", headers: { "Clay-Source": "1", "Clay-Lines": "1" } });
  if (!answer.ok) throw new Error("the page answered " + answer.status);
  const name = documentName(page.pathname) + (/\.(?:htmlclay|hyperclay)$/i.exec(page.pathname)?.[0] ?? ".html");
  await downloadCopy({ html: await answer.arrayBuffer(), name, address: page.href, read, release: new URL(runtime, location.href).href, say: (text) => { said.textContent = text; } });
}

start().catch((error) => {
  console.error("could not build the download", error);
  said.textContent = said.dataset.failed;
});
