"use strict";
const {test}=require("node:test"),assert=require("node:assert/strict");
const {readFileSync}=require("node:fs"),vm=require("node:vm");
const code=readFileSync(__dirname+"/../web/app.js","utf8");
function harness(fetch){
 const controls=new Map();
 const element=()=>({value:"",children:[],listeners:{},append(e){this.children.push(e)},replaceChildren(){this.children=[]},addEventListener(n,f){this.listeners[n]=f},setAttribute(){},focus(){this.focused=true},click(){return this.listeners.click?.()}});
 const get=id=>{if(!controls.has(id))controls.set(id,element());return controls.get(id)};
 const downloads=[];
 vm.runInNewContext(code,{TextEncoder,document:{getElementById:get,createElement:element},fetch,Blob,URL:{createObjectURL(b){downloads.push(b);return "blob:test"},revokeObjectURL(){}},setTimeout:fn=>fn()});
 return {get,downloads,submit:()=>get("analysis").listeners.submit({preventDefault(){}})};
}
function q(n,d="1",decimal=n){return {numerator:n,denominator:d,decimal}}
function report(comparison){
 return {scope:"partial_observed_only",coverage_percent:q("75"),observed_buckets:3,missing_buckets:1,zero_traffic_buckets:1,observed_requests:15000,observed_failures:25,sli_percent:q("599","6","99.833333"),target_percent:"99.9",budget_status:"overspent",allowed_failures:q("15"),remaining_failures:q("-10"),remaining_fraction:q("-2","3","-0.666667"),burn_ratio:q("5","3","1.666667"),expected_buckets:1,buckets:[{start:"2026-06-01T00:00:00Z",state:"missing",requests:null,failures:null,failure_percent:null}],...(comparison?{comparison:{target_percent:"99.5",budget_status:"remaining",allowed_failures:q("75"),remaining_failures:q("50"),remaining_fraction:q("2","3","0.666667"),burn_ratio:q("1","3","0.333333")}}:{})};
}
function flat(element){return (element.textContent||"")+" "+element.children.map(flat).join(" ")}
test("optional comparison draws observed-only budget and exact raw download; edits invalidate",async()=>{
 const requests=[],reports=[];
 const {get,submit,downloads}=harness(async(path,options)=>{
 requests.push(JSON.parse(options.body));const r=JSON.stringify(report(requests.at(-1).compare_target_percent!==""));reports.push(r);return {ok:true,text:async()=>r}
 });
 assert.equal(requests.length,0,"sample must stay local");
 await submit();assert.equal(requests[0].compare_target_percent,"99.5");
 assert.equal(get("results").hidden,false);assert.equal(get("what-if").hidden,false);
 assert.match(get("scope").textContent,/full-window SLI and error budget are unknown/);
 const cards=flat(get("scenarios"));
 assert.match(cards,/Baseline · 99\.9%.*Overspent \(observed requests\).*What-if · 99\.5%.*Remaining \(observed requests\)/);
 assert.match(cards,/0\.333333×/);
 get("download").click();assert.equal(await downloads[0].text(),reports[0]);
 get("compare-target").value="";get("compare-target").listeners.input();
 assert.equal(get("results").hidden,true);get("download").click();assert.equal(downloads.length,1);
 await submit();assert.equal(requests[1].compare_target_percent,"");
 assert.equal(get("what-if").hidden,true);assert.equal(get("scenarios").children.length,0);
});
test("changing second target while pending discards stale results",async()=>{
 let finish;
 const {get,submit,downloads}=harness(()=>new Promise(resolve=>finish=resolve));
 const pending=submit();get("compare-target").value="99.99";get("compare-target").listeners.input();
 finish({ok:true,text:async()=>JSON.stringify(report(true))});await pending;
 assert.equal(get("results").hidden,true);get("download").click();assert.equal(downloads.length,0);
});

test("adjacent windows communicate incomplete coverage; clearing minutes opts out",async()=>{
 const requests=[];
 const {get,submit}=harness(async(path,options)=>{
 const input=JSON.parse(options.body);requests.push(input);const r=report(false);
 if(input.lookback_minutes){const earlier={start:"00:00",end:"00:30",coverage_percent:q("100"),missing_buckets:0,zero_traffic_buckets:0,observed_requests:15000,observed_failures:25,scope:"complete_observed_window",burn_ratio:q("5","3","1.666667")};
 r.window_comparison={target_percent:"99.9",lookback_minutes:30,direction:"unknown",previous:earlier,recent:{...earlier,start:"00:30",end:"01:00",coverage_percent:q("50"),missing_buckets:1,zero_traffic_buckets:1,observed_requests:0,observed_failures:0,scope:"unknown_no_traffic",burn_ratio:null}}}
 return {ok:true,text:async()=>JSON.stringify(r)}
 });
 await submit();assert.equal(requests[0].lookback_minutes,30);assert.equal(get("window-comparison").hidden,false);
 assert.match(get("window-direction").textContent,/Trend unknown/);
 assert.match(flat(get("window-cards")),/Previous.*1\.666667×.*Recent.*Observed burn: Unknown.*No observed requests/);
 get("lookback").value="";get("lookback").listeners.input();assert.equal(get("results").hidden,true);
 await submit();assert.equal("lookback_minutes" in requests[1],false);assert.equal(get("window-comparison").hidden,true);
});


test("failure contributors show observed shares and jump to the original timeline bucket",async()=>{
 const result=report(false);
 result.expected_buckets=102;
 result.buckets=Array.from({length:102},(_,i)=>({start:"bucket "+i,state:"observed",requests:100,failures:i===67?20:0,failure_percent:q(i===67?"20":"0")}));
 result.failure_contributors={status:"observed_failures",failed_buckets:6,represented_failures:20,other_failures:5,represented_share_percent:q("80"),top:[{
 bucket_index:67,start:"bucket 67",requests:100,failures:20,observed_failure_share_percent:q("80"),failure_percent:q("20"),burn_ratio:q("200")
 }]};
 const raw=JSON.stringify(result);
 const {get,submit,downloads}=harness(async()=>({ok:true,text:async()=>raw}));
 await submit();
 assert.equal(get("failure-contributors").hidden,false);
 assert.match(get("contributors-summary").textContent,/20 of 25 observed failures \(80%\).*5 observed failures.*Missing intervals remain unknown/);
 const card=get("contributor-cards").children[0];
 assert.match(flat(card),/bucket 67.*20 of 100 requests failed.*80% of observed failures.*Baseline burn: 200×/);
 const jump=card.children.at(-1);
 jump.click();
 assert.equal(get("pageinfo").textContent,"51–100 of 102 buckets");
 const rows=get("rows").children;
 assert.equal(rows[17].children[0].textContent,"bucket 67");
 assert.equal(rows[17].focused,true);
 get("download").click();
 assert.equal(await downloads[0].text(),raw);
 get("csv").listeners.input();
 assert.equal(get("results").hidden,true);
 jump.click(); // stale detached button cannot change current report.
 assert.equal(get("pageinfo").textContent,"51–100 of 102 buckets");
});

test("no traffic and no observed failures are distinguished; legacy report hides diagnostics",async()=>{
 const r=report(false);
 const {get,submit}=harness(async()=>({ok:true,text:async()=>JSON.stringify(r)}));
 for(const [status,message] of [["no_observed_traffic",/failure attribution is unknown/],["no_observed_failures",/No failed requests in the supplied traffic/]]){
 r.failure_contributors={status,top:[],represented_share_percent:null};
 await submit();
 assert.equal(get("failure-contributors").hidden,false);
 assert.match(get("contributors-summary").textContent,message);
 assert.match(get("contributors-summary").textContent,/Missing intervals remain unknown/);
 assert.equal(get("contributor-cards").children.length,0);
 }
 delete r.failure_contributors;
 await submit();
 assert.equal(get("failure-contributors").hidden,true);
});

test("burn episodes show known duration, unknown gaps and jump to the original start",async()=>{
 const r=report(false);
 r.interval_minutes=15;r.expected_buckets=102;
 r.buckets=Array.from({length:102},(_,i)=>i===69?{start:"bucket "+i,state:"missing",requests:null,failures:null,failure_percent:null}:{start:"bucket "+i,state:"observed",requests:100,failures:[67,68,70].includes(i)?20:0,failure_percent:q([67,68,70].includes(i)?"20":"0")});
 r.burn_episodes={status:"observed_above_target",episodes:2,above_target_buckets:3,unknown_buckets:1,represented_buckets:3,other_above_target_buckets:0,top:[
  {start_bucket_index:67,start:"bucket 67",end_exclusive:"bucket 69",buckets:2,observed_requests:200,observed_failures:40,burn_ratio:q("200")},
  {start_bucket_index:70,start:"bucket 70",end_exclusive:"bucket 71",buckets:1,observed_requests:100,observed_failures:20,burn_ratio:q("200")}
 ]};
 const raw=JSON.stringify(r);
 const {get,submit,downloads}=harness(async()=>({ok:true,text:async()=>raw}));
 await submit();
 assert.equal(get("burn-episodes").hidden,false);
 assert.match(get("episodes-summary").textContent,/2 observed runs across 3 above-target buckets.*1 missing or zero-traffic buckets have unknown burn/);
 const card=get("episode-cards").children[0];
 assert.match(flat(card),/bucket 67 to bucket 69.*2 buckets · 30 minutes.*40 of 200.*200×/);
 card.children.at(-1).click();
 assert.equal(get("rows").children[17].focused,true);
 get("download").click();assert.equal(await downloads[0].text(),raw);
 get("csv").listeners.input();card.children.at(-1).click();assert.equal(get("results").hidden,true);
});

test("burn episode empty states and legacy reports remain explicit",async()=>{
 const r=report(false);
 const {get,submit}=harness(async()=>({ok:true,text:async()=>JSON.stringify(r)}));
 for(const [status,message] of [["no_observed_traffic",/above-target burn is unknown/],["no_above_target_buckets",/No supplied nonempty bucket exceeded/]]){
  r.burn_episodes={status,unknown_buckets:2,top:[]};await submit();
  assert.match(get("episodes-summary").textContent,message);
  assert.match(get("episodes-summary").textContent,/2 missing or zero-traffic/);
  assert.equal(get("episode-cards").children.length,0);
 }
 delete r.burn_episodes;await submit();assert.equal(get("burn-episodes").hidden,true);
});
