import { test, expect, spyOn } from 'bun:test';
import { handleCOSImageUpload } from './cos-image-upload.js';
import { encodeBase64Url, hmacSha256 } from './token.js';
import { activeVideoTransfers } from './video-transfer.js';

globalThis.FixedLengthStream ??= class extends TransformStream {
  constructor(size) {
    let n = 0;
    super({ transform(chunk, c) { n += chunk.byteLength; if (n > size) throw Error('overflow'); c.enqueue(chunk); }, flush() { if (n !== size) throw Error('truncated'); } });
  }
};
const key = new Uint8Array(32).fill(41);
const host = 'video-1234567890.cos.ap-guangzhou.myqcloud.com';
const objectKey = 'transient/video/v1/image-reference/'+'1'.repeat(32);
const target = `https://${host}/${objectKey}?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=fixture&X-Amz-Expires=600&X-Amz-SignedHeaders=host%3Bcontent-md5%3Bx-cos-forbid-overwrite`;
const env = { COS_VIDEO_UPLOAD_HOST:host, DELIVERY_SIGNING_KEYS:'k1='+encodeBase64Url(key) };
async function request(change={}, body='reference', domain='cos-image-upload-v1', tamper=false) {
  const raw=JSON.stringify({object_key:objectKey,target_url:target,size:9,content_type:'image/png',content_md5:'nXd/OF09/siBXSD3SWAm3A==',expires_at:Math.floor(Date.now()/1000)+90,...change});
  const signature=encodeBase64Url(await hmacSha256(key,new TextEncoder().encode(domain+'\n'+raw)));
  return new Request('https://delivery.example/internal/cos-image-upload',{method:'POST',body,headers:{'content-type':'image/png','content-length':'9','x-transfer-metadata':encodeBase64Url(new TextEncoder().encode(raw+(tamper?' ':''))),'x-transfer-key-id':'k1','x-transfer-signature':signature}});
}
test('inline image streams into the exact COS capability without R2 or a second copy',async()=>{
  let calls=0;
  const r=await handleCOSImageUpload(await request(),env,async(url,options)=>{
    calls++; expect(url).toBe(target); expect(options.redirect).toBe('manual');
    expect(options.headers['Content-MD5']).toBe('nXd/OF09/siBXSD3SWAm3A==');
    expect(options.headers['x-cos-forbid-overwrite']).toBe('true');
    expect(options.headers.Authorization).toBeUndefined();
    expect(await new Response(options.body).text()).toBe('reference');return new Response(null,{status:200});
  });
  expect(r.status).toBe(200);expect((await r.json()).size).toBe(9);expect(calls).toBe(1);
});
test('URL-only reference images target only the separately configured object bucket',async()=>{
  const objectHost='objects-1234567890.cos.ap-guangzhou.myqcloud.com';
  const key='transient/image/v1/cos-object/'+'2'.repeat(32);
  const url=target.replace(host,objectHost).replace(objectKey,key);
  const objectEnv={...env,COS_OBJECT_UPLOAD_HOST:objectHost};
  const change={object_key:key,target_url:url};
  let calls=0;
  const fetcher=async(u,options)=>{calls++;expect(u).toBe(url);await new Response(options.body).arrayBuffer();return new Response(null,{status:200})};
  expect((await handleCOSImageUpload(await request(change),objectEnv,fetcher)).status).toBe(200);
  expect(calls).toBe(1);
  for (const metadata of [
    {...change,target_url:url.replace(objectHost,host)},
    {...change,object_key:key.replace('transient/image/','artifact/image/')},
    {object_key:objectKey,target_url:target.replace(host,objectHost)},
  ]) expect((await handleCOSImageUpload(await request(metadata),objectEnv,fetcher)).status).toBe(400);
  expect((await handleCOSImageUpload(await request(change),env,fetcher)).status).toBe(400);
  expect(calls).toBe(1);
});
test('bad metadata, domain replay, targets, length and MIME never reach storage',async()=>{
  let calls=0;const fetcher=async()=>{calls++;throw Error('forbidden')};
  expect((await handleCOSImageUpload(await request({},'reference',undefined,true),env,fetcher)).status).toBe(403);
  expect((await handleCOSImageUpload(await request({},'reference','cos-video-transfer-v1'),env,fetcher)).status).toBe(403);
  for(const change of [{expires_at:0},{size:5*1024**3+1},{size:8},{content_type:'text/html'},{content_md5:'invalid'},
    {target_url:target.replace(host,'evil.example')},{target_url:target.replace('content-md5','other')},{object_key:'artifact/image/v1/'+'1'.repeat(32)}]) {
    expect((await handleCOSImageUpload(await request(change),env,fetcher)).status).toBe(400);
  }
  expect(calls).toBe(0);
});
test('asynchronous generated images keep their own COS image-job prefix',async()=>{
  const objectHost='objects-1234567890.cos.ap-guangzhou.myqcloud.com';
  const jobKey='transient/image-job/v1/cos-object/'+'3'.repeat(32);
  const jobURL=target.replace(host,objectHost).replace(objectKey,jobKey);
  let calls=0;
  const r=await handleCOSImageUpload(await request({object_key:jobKey,target_url:jobURL}),{...env,COS_OBJECT_UPLOAD_HOST:objectHost},async(url,options)=>{
    calls++;expect(url).toBe(jobURL);
    expect(options.headers['x-cos-forbid-overwrite']).toBe('true');
    expect(await new Response(options.body).text()).toBe('reference');
    return new Response(null,{status:200});
  });
  expect(r.status).toBe(200);expect(calls).toBe(1);
});
test('truncation and COS rejection cannot publish a receipt and release the slot',async()=>{
  const consume=async(url,options)=>{await new Response(options.body).arrayBuffer();return new Response(null,{status:200})};
  expect((await handleCOSImageUpload(await request({},'short'),env,consume)).status).toBe(502);
  expect((await handleCOSImageUpload(await request(),env,async()=>new Response(null,{status:409}))).status).toBe(502);
  expect((await handleCOSImageUpload(await request(),env,consume)).status).toBe(200);
});
test('busy video delivery does not block inline reference uploads',async()=>{
  for(let i=0;i<8;i++) activeVideoTransfers.set('busy-'+i,true);
  try {
    const r=await handleCOSImageUpload(await request(),env,async(url,options)=>{await new Response(options.body).arrayBuffer();return new Response(null,{status:200})});
    expect(r.status).toBe(200);
  } finally { for(let i=0;i<8;i++) activeVideoTransfers.delete('busy-'+i); }
});
test('compatibility uploads above 70 MB stream within the platform limit',async()=>{
  const size=80*1024*1024, chunk=new Uint8Array(1024*1024);
  let count=0, received=0;
  const body=new ReadableStream({pull(c){if(count++<80)c.enqueue(chunk);else c.close();}});
  const incoming=await request({size},body);
  incoming.headers.set('content-length',String(size));
  const r=await handleCOSImageUpload(incoming,env,async(url,options)=>{
    const reader=options.body.getReader();
    for(;;){const {value,done}=await reader.read();if(done)break;received+=value.byteLength;}
    return new Response(null,{status:200});
  });
  expect(r.status).toBe(200);expect(received).toBe(size);expect((await r.json()).size).toBe(size);
});
test('uploads have no extra timer and more than eight distinct keys can finish',async()=>{
  let release;
  const gate=new Promise(resolve=>{release=resolve;});
  const pending=[];
  const timer=spyOn(globalThis,'setTimeout').mockImplementation(()=>{throw Error('unexpected upload deadline');});
  try {
    for(let i=0;i<9;i++){
      const key='transient/video/v1/image-reference/'+i.toString(16).padStart(32,'0');
      const req=await request({object_key:key,target_url:target.replace(objectKey,key)});
      pending.push(handleCOSImageUpload(req,env,async(url,options)=>{
        await new Response(options.body).arrayBuffer();await gate;return new Response(null,{status:200});
      }));
    }
    release();
    const results=await Promise.all(pending);
    expect(results.every(r=>r.status===200)).toBe(true);expect(timer).not.toHaveBeenCalled();
  } finally {release();timer.mockRestore();await Promise.all(pending);}
});
test('request cancellation releases a key even when fetch and response cancellation stall',async()=>{
  let started;
  const began=new Promise(resolve=>{started=resolve;});
  const controller=new AbortController();
  const incoming=new Request(await request(),{signal:controller.signal});
  const pending=handleCOSImageUpload(incoming,env,async()=>{started();return new Promise(()=>{});});
  await began;controller.abort();expect((await pending).status).toBe(502);
  const resumed=await handleCOSImageUpload(await request(),env,async(url,options)=>{
    await new Response(options.body).arrayBuffer();
    return new Response(new ReadableStream({cancel(){return new Promise(()=>{});}}),{status:200});
  });
  expect(resumed.status).toBe(200);
},1000);
test('COS failures preserve status and identifiers without raw error text',async()=>{
  const secret = 'https://private.example/?signature=DO_NOT_LOG';
  const r=await handleCOSImageUpload(await request(),env,async()=>new Response(`<Error><Code>RequestTimeout</Code><Message>${secret}</Message><RequestId>cos-request-123</RequestId></Error>`,{status:400}));
  expect(r.status).toBe(502);
  const receipt=await r.json();
  expect(receipt).toEqual({error:'cos_put_failed',storage_status:400,storage_code:'RequestTimeout',storage_request_id:'cos-request-123'});
  expect(JSON.stringify(receipt)).not.toContain(secret);
});
test('COS request identifiers retain vendor base64 padding',async()=>{
  const id='NjAxZDExZDdfOTAyNDUzMTVfMTM1YV8xZGMyM2Q=';
  const r=await handleCOSImageUpload(await request(),env,async()=>new Response('<Error><Code>BadDigest</Code></Error>',{status:400,headers:{'x-cos-request-id':id}}));
  expect((await r.json()).storage_request_id).toBe(id);
});
test('COS diagnostics reject unsafe identifiers and bound a never-ending body',async()=>{
  let cancelled=false;
  const response=new Response(new ReadableStream({start(c){c.enqueue(new TextEncoder().encode('<Error><Code>https://secret</Code><RequestId>credential=SECRET</RequestId>'+ 'x'.repeat(5000)));},cancel(){cancelled=true}}),{status:503});
  const r=await handleCOSImageUpload(await request(),env,async()=>response);
  expect(await r.json()).toEqual({error:'cos_put_failed',storage_status:503});
  expect(cancelled).toBe(true);
});
test('a short stalled COS error and stalled cancellation release the upload slot',async()=>{
  let cancelled=false;
  const response=new Response(new ReadableStream({
    start(c){c.enqueue(new TextEncoder().encode('<Error><Code>RequestTimeout</Code>'));},
    cancel(){cancelled=true;return new Promise(()=>{});}
  }),{status:400});
  const failed=await handleCOSImageUpload(await request(),env,async()=>response);
  expect(await failed.json()).toEqual({error:'cos_put_failed',storage_status:400,storage_code:'RequestTimeout'});
  expect(cancelled).toBe(true);
  const resumed=await handleCOSImageUpload(await request(),env,async(url,options)=>{
    await new Response(options.body).arrayBuffer();return new Response(null,{status:200});
  });
  expect(resumed.status).toBe(200);
},3000);
