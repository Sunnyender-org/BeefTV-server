import { test, expect } from 'bun:test';
import { handleVideoTransfer, handleVideoArchive, allowedVideoSource } from './video-transfer.js';
import { encodeBase64Url, hmacSha256 } from './token.js';
const key = new Uint8Array(32).fill(41);
const objectKey = 'transient/video/v1/' + '1'.repeat(32);
async function request(change = {}, tamper = false) {
 const raw = JSON.stringify({ object_key: objectKey, source_url: 'https://video.example/media.mp4', expires_at: Math.floor(Date.now()/1000)+90, max_bytes: 256*1024*1024, ...change });
 const signature = encodeBase64Url(await hmacSha256(key, new TextEncoder().encode('video-transfer-v1\n'+raw)));
 return new Request('https://delivery.example/internal/video-transfer', { method: 'POST', body: tamper ? raw+' ' : raw, headers: { 'x-transfer-key-id':'k1','x-transfer-signature':signature } });
}
function setup(){
 const objects=new Map();let calls=0;
 const env={VIDEO_TRANSFER_ENABLED:'true',DELIVERY_SIGNING_KEYS:'k1='+encodeBase64Url(key),DELIVERY_BUCKET:{
  head:async k=>objects.get(k)||null,
  delete:async k=>objects.delete(k),
  put:async(k,body,options)=>{expect(options.onlyIf.get('If-None-Match')).toBe('*');const bytes=new Uint8Array(await new Response(body).arrayBuffer());if(objects.has(k))return null;const obj={size:bytes.length,customMetadata:options.customMetadata};objects.set(k,obj);return obj;},
 }};
 const fetcher=async()=>{calls++;return new Response(new Uint8Array(12),{headers:{'content-length':'12','content-type':'video/mp4'}})};
 return {env,fetcher,calls:()=>calls,objects};
}
test('signed streaming transfer and repeated receipt do not download again',async()=>{
 const s=setup();let r=await handleVideoTransfer(await request(),s.env,s.fetcher);expect(r.status).toBe(200);expect((await r.json()).size).toBe(12);
 r=await handleVideoTransfer(await request(),s.env,s.fetcher);expect((await r.json()).reused).toBe(true);expect(s.calls()).toBe(1);
});
test('provider CDN changes need no domain configuration',async()=>{
 for(const host of ['ark-acg-cn-beijing.tos-cn-beijing.volces.com','example-bucket-prod-assets-1250000004.cos.accelerate.myqcloud.com','example-bucket-prod-assets-1250000004.cos.ap-guangzhou.myqcloud.com','new-provider-cdn.example']){
  const s=setup();s.env.VIDEO_SOURCE_HOSTS='obsolete.example';
  const source_url='https://'+host+'/video.mp4?signature=fixture';
  const r=await handleVideoTransfer(await request({source_url}),s.env,async(url,options)=>{
   expect(url).toBe(source_url);expect(options.redirect).toBe('manual');expect(options.headers.Authorization).toBeUndefined();return s.fetcher();
  });
  expect(r.status).toBe(200);expect(s.calls()).toBe(1);
 }
});
test('URL guards refuse local addresses and credentials before fetching',async()=>{
 const s=setup();
 for(const source_url of ['http://cdn.example/video.mp4','https://user@cdn.example/v.mp4','https://cdn.example:8443/v.mp4','https://cdn.example/v.mp4#fragment','https://cdn.example/v1/videos/task/content','https://cdn.example/%76%31/videos/task/content','https://127.0.0.1/x','https://127.1/x','https://2130706433/x','https://0x7f000001/x','https://[::1]/x','https://10.0.0.1/x','https://169.254.169.254/x','https://localhost/x','https://storage.localhost/x','https://storage.local/x','https://metadata.google.internal/x','https://storage.lan/x','https://storage.home/x','not-a-url']){
  expect(allowedVideoSource(source_url)).toBe(false);
  expect((await handleVideoTransfer(await request({source_url}),s.env,s.fetcher)).status).toBe(400);
 }
 expect(s.calls()).toBe(0);
});
test('tampering, expiry, object namespace and invalid destinations never fetch',async()=>{
 const s=setup();expect((await handleVideoTransfer(await request({},true),s.env,s.fetcher)).status).toBe(403);
 for(const change of [{expires_at:0},{object_key:'artifact/file/v1/'+'1'.repeat(32)},{source_url:'http://cdn.example/video'},{source_url:'https://video.example@127.0.0.1/video'},{max_bytes:0},{max_bytes:-1},{max_bytes:2*1024*1024*1024+1}])expect((await handleVideoTransfer(await request(change),s.env,s.fetcher)).status).toBe(400);
 expect(s.calls()).toBe(0);
});
test('bounded video max_bytes supports both legacy 256 MiB and 2 GiB transfers',async()=>{
 const s=setup();
 expect((await handleVideoTransfer(await request({max_bytes:2*1024*1024*1024}),s.env,async()=>new Response(new Uint8Array(12),{headers:{'content-length':'12','content-type':'video/mp4'}}))).status).toBe(200);
 const s2=setup();
 expect((await handleVideoTransfer(await request({object_key:'transient/video/v1/'+'9'.repeat(32),max_bytes:2*1024*1024*1024}),s2.env,async()=>new Response('x',{headers:{'content-length':String(2*1024*1024*1024+1),'content-type':'video/mp4'}}))).status).toBe(422);
});
test('redirects and oversized sources are refused without storage',async()=>{
 for(const response of [new Response(null,{status:302,headers:{location:'https://127.0.0.1'}}),new Response('x',{headers:{'content-length':String(257*1024*1024),'content-type':'video/mp4'}})]){
  const s=setup();expect((await handleVideoTransfer(await request(),s.env,async()=>response)).status).toBe(422);expect(s.objects.size).toBe(0);
 }
});
test('concurrent duplicate transfer has one active owner and remains retryable',async()=>{
 const s=setup();let release;const gate=new Promise(r=>release=r);let entered;const started=new Promise(r=>entered=r);
 const first=handleVideoTransfer(await request(),s.env,async()=>{entered();await gate;return s.fetcher()});await started;
 expect((await handleVideoTransfer(await request(),s.env,s.fetcher)).status).toBe(409);release();expect((await first).status).toBe(200);
});
test('failure releases active ownership and disabled endpoint stays closed',async()=>{
 const s=setup();expect((await handleVideoTransfer(await request(),s.env,async()=>{throw Error('network')})).status).toBe(502);
 expect((await handleVideoTransfer(await request(),s.env,s.fetcher)).status).toBe(200);
 expect((await handleVideoTransfer(await request(),{...s.env,VIDEO_TRANSFER_ENABLED:'false'},s.fetcher)).status).toBe(404);
});
test('a truncated source cannot leave a reusable corrupt object',async()=>{
 const s=setup();const truncated=async()=>new Response('short',{headers:{'content-length':'12','content-type':'video/mp4'}});
 expect((await handleVideoTransfer(await request(),s.env,truncated)).status).toBe(502);expect(s.objects.size).toBe(0);
 expect((await handleVideoTransfer(await request(),s.env,s.fetcher)).status).toBe(200);
});

test('video archive capability has separate domain, durable namespace and size cap',async()=>{
 const s=setup(),target='artifact/file/v1/'+'2'.repeat(32);
 async function archiveRequest(change={},domain='video-archive-v1'){
  const raw=JSON.stringify({object_key:target,source_url:'https://video.example/media.mp4',expires_at:Math.floor(Date.now()/1000)+90,max_bytes:100*1024*1024,...change});
  return new Request('https://delivery.example/internal/video-archive',{method:'POST',body:raw,headers:{'x-transfer-key-id':'k1','x-transfer-signature':encodeBase64Url(await hmacSha256(key,new TextEncoder().encode(domain+'\n'+raw)))}});
 }
 expect((await handleVideoArchive(await archiveRequest({},'video-transfer-v1'),s.env,s.fetcher)).status).toBe(403);
 expect((await handleVideoArchive(await archiveRequest({object_key:objectKey}),s.env,s.fetcher)).status).toBe(400);
 expect((await handleVideoArchive(await archiveRequest({max_bytes:256*1024*1024}),s.env,s.fetcher)).status).toBe(400);
 expect((await handleVideoArchive(await archiveRequest(),s.env,s.fetcher)).status).toBe(200);
 expect((await handleVideoArchive(await archiveRequest(),s.env,s.fetcher)).status).toBe(200);
 expect(s.calls()).toBe(1);expect(s.objects.has(target)).toBe(true);
});

const pressureTest=process.env.VIDEO_TRANSFER_CAPACITY_TEST==='1'?test:test.skip;
for(const count of [100,300]) pressureTest(`stream ${count} representative 15.7 MB videos with eight transfer slots`,async()=>{
 const size=15_700_000,chunk=new Uint8Array(65536),objects=new Map();let next=0,inFlight=0,peak=0,totalBytes=0,fetches=0;
 const env={VIDEO_TRANSFER_ENABLED:'true',DELIVERY_SIGNING_KEYS:'k1='+encodeBase64Url(key),DELIVERY_BUCKET:{
  head:async k=>objects.get(k)||null,
  delete:async k=>objects.delete(k),
  put:async(k,body,options)=>{
   let bytes=0;const reader=body.getReader();for(;;){const value=await reader.read();if(value.done)break;bytes+=value.value.byteLength;}
   totalBytes+=bytes;const meta={size:bytes,customMetadata:options.customMetadata};objects.set(k,meta);return meta;
  },
 }};
 const fetcher=async()=>{
  fetches++;let remaining=size;
  return new Response(new ReadableStream({async pull(controller){if(!remaining){controller.close();return}await Bun.sleep(1);const n=Math.min(remaining,chunk.length);controller.enqueue(chunk.subarray(0,n));remaining-=n;}}),{headers:{'content-length':String(size),'content-type':'video/mp4'}});
 };
 const began=performance.now(),rssStart=process.memoryUsage().rss;let rssPeak=rssStart;
 const monitor=setInterval(()=>{rssPeak=Math.max(rssPeak,process.memoryUsage().rss)},10);
 try{
  await Promise.all(Array.from({length:8},async()=>{for(;;){const index=next++;if(index>=count)return;inFlight++;peak=Math.max(peak,inFlight);try{
   const response=await handleVideoTransfer(await request({object_key:'transient/video/v1/'+(10000+index).toString(16).padStart(32,'0')}),env,fetcher);
   expect(response.status).toBe(200);expect((await response.json()).size).toBe(size);
  }finally{inFlight--;}}}));
 }finally{clearInterval(monitor)}
 expect(objects.size).toBe(count);expect(fetches).toBe(count);expect(totalBytes).toBe(count*size);expect(peak).toBe(8);
 const replay=await handleVideoTransfer(await request({object_key:'transient/video/v1/'+(10000).toString(16).padStart(32,'0')}),env,fetcher);expect((await replay.json()).reused).toBe(true);expect(fetches).toBe(count);
 console.log(JSON.stringify({event:'CF_STREAM_PRESSURE',tasks:count,bytes_each:size,logical_bytes:totalBytes,max_active:peak,seconds:Number(((performance.now()-began)/1000).toFixed(3)),rss_growth_mb:Number(((rssPeak-rssStart)/1e6).toFixed(2)),scope:'local worker code; synthetic throttled stream and metadata-only R2 sink; no Cloudflare network or generation'}));
},60000);
