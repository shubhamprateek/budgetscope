"use strict";
const $=id=>document.getElementById(id);
const fields=["start","end","interval","target","compare-target","lookback","csv"].map($);
let current, rawReport, page=0, revision=0, readVersion=0, reading=false;
const pageSize=50;
function clear(){
 revision++; current=undefined;rawReport=undefined;$("results").hidden=true;
}
function edit(){
 readVersion++;reading=false;clear();$("status").textContent="Inputs changed. Analyze again.";
}
fields.forEach(e=>e.addEventListener("input",edit));
$("sample").addEventListener("click",()=>{
 fields.forEach((e,i)=>e.value=[
 "2026-06-01T00:00:00Z","2026-06-01T01:00:00Z","15","99.9","99.5","30",
 "bucket_start,request_count,failed_count\n2026-06-01T00:00:00Z,10000,5\n2026-06-01T00:15:00Z,5000,20\n2026-06-01T00:45:00Z,0,0\n"
 ][i]);edit();$("status").textContent="Sample loaded: includes a missing bucket, zero traffic, two adjacent windows and a second target. Analyze to compare budgets.";
});
$("file").addEventListener("change",async()=>{
 const file=$("file").files[0];$("file").value="";if(!file)return;
 const sequence=++readVersion;reading=true;
 if(file.size>384*1024){reading=false;$("status").textContent="CSV exceeds 384 KiB.";return}
 try{
 const value=(await file.text()).replace(/^\uFEFF/,"");
 if(sequence!==readVersion)return;
 $("csv").value=value;clear();$("status").textContent="CSV loaded locally. Analyze to send it.";
 }catch{if(sequence===readVersion)$("status").textContent="Could not read CSV."}
 finally{if(sequence===readVersion)reading=false}
});
function add(parent,tag,text,className){
 const e=document.createElement(tag);e.textContent=text;if(className)e.className=className;parent.append(e);return e;
}
function value(q,suffix=""){return q===null?"Unknown":q.decimal+suffix}
function budgetStatus(s){
 return {
 overspent:"Overspent (observed requests)",exhausted:"Exhausted (observed requests)",
 remaining:"Remaining (observed requests)",unknown_no_traffic:"Unknown (no observed requests)"
 }[s]||"Unknown";
}
function renderScenarios(x){
 $("scenarios").replaceChildren();$("what-if").hidden=!x.comparison;
 if(!x.comparison)return;
 for(const [label,s] of [["Baseline",x],["What-if",x.comparison]]){
 const card=add($("scenarios"),"article","");
 add(card,"h4",label+" · "+s.target_percent+"%");
 add(card,"p",budgetStatus(s.budget_status),"value");
 for(const [name,text] of [
 ["Allowed failures",value(s.allowed_failures)],["Remaining failures",value(s.remaining_failures)],
 ["Remaining budget fraction",value(s.remaining_fraction)],["Burn ratio",value(s.burn_ratio,"×")]
 ]){
 add(card,"p",name,"muted");add(card,"p",text);
 }
 }
}
function renderWindows(x){
 const comparison=x.window_comparison, cards=$("window-cards");
 cards.replaceChildren();$("window-comparison").hidden=!comparison;
 if(!comparison)return;
 $("window-direction").textContent={
 lower:"Recent observed burn is lower.",higher:"Recent observed burn is higher.",unchanged:"Both observed burn rates are equal.",
 unknown:"Trend unknown: both windows require full bucket coverage and observed requests."
 }[comparison.direction];
 for(const [label,w] of [["Previous",comparison.previous],["Recent",comparison.recent]]){
 const card=add(cards,"article","");
 add(card,"h4",label+" · "+comparison.target_percent+"% target");
 add(card,"p",w.start+" to "+w.end,"muted");
 add(card,"p","Coverage: "+value(w.coverage_percent,"%")+" · "+w.missing_buckets+" missing · "+w.zero_traffic_buckets+" zero traffic");
 add(card,"p",w.observed_requests+" requests · "+w.observed_failures+" failures");
 add(card,"p","Observed burn: "+value(w.burn_ratio,"×"),"value");
 if(w.scope==="partial_observed_only")add(card,"p","Observed requests only; full window unknown.","muted");
 if(w.scope==="unknown_no_traffic")add(card,"p","No observed requests; burn unknown.","muted");
 }
}
function renderContributors(x){
 const c=x.failure_contributors, cards=$("contributor-cards");
 cards.replaceChildren();$("failure-contributors").hidden=!c;
 if(!c)return;
 const partial=x.missing_buckets>0?" Missing intervals remain unknown.":"";
 if(c.status==="no_observed_traffic"){
 $("contributors-summary").textContent="No observed requests; failure attribution is unknown."+partial;return;
 }
 if(c.status==="no_observed_failures"){
 $("contributors-summary").textContent="No failed requests in the supplied traffic."+partial;return;
 }
 $("contributors-summary").textContent="Top "+c.top.length+" of "+c.failed_buckets+" failure intervals account for "+c.represented_failures+" of "+x.observed_failures+" observed failures ("+value(c.represented_share_percent,"%")+"). "+c.other_failures+" observed failures are outside this list."+partial;
 for(const row of c.top){
 const card=add(cards,"article","");
 add(card,"h4",row.start);
 add(card,"p",row.failures+" of "+row.requests+" requests failed","value");
 add(card,"p",value(row.observed_failure_share_percent,"%")+" of observed failures");
 add(card,"p","Failure rate: "+value(row.failure_percent,"%"));
 add(card,"p","Baseline burn: "+value(row.burn_ratio,"×"));
 const jump=add(card,"button","Show in timeline","secondary");
 jump.type="button";jump.setAttribute("aria-label","Show "+row.start+" in the timeline");
 jump.addEventListener("click",()=>{
 if(current!==x||!Number.isInteger(row.bucket_index)||row.bucket_index<0||row.bucket_index>=x.buckets.length||x.buckets[row.bucket_index].start!==row.start)return;
 page=Math.floor(row.bucket_index/pageSize);renderPage(row.bucket_index);
 });
 }
}
function renderEpisodes(x){
 const e=x.burn_episodes, cards=$("episode-cards");
 cards.replaceChildren();$("burn-episodes").hidden=!e;
 if(!e)return;
 const unknown=e.unknown_buckets+" missing or zero-traffic buckets have unknown burn.";
 if(e.status==="no_observed_traffic"){
 $("episodes-summary").textContent="No observed requests; above-target burn is unknown. "+unknown;return;
 }
 if(e.status==="no_above_target_buckets"){
 $("episodes-summary").textContent="No supplied nonempty bucket exceeded the baseline allowance. "+unknown;return;
 }
 $("episodes-summary").textContent=e.episodes+" observed runs across "+e.above_target_buckets+
 " above-target buckets. The longest "+e.top.length+" runs cover "+e.represented_buckets+
 " buckets; "+e.other_above_target_buckets+" above-target buckets are outside this list. "+unknown;
 for(const run of e.top){
 const card=add(cards,"article","");
 add(card,"h4",run.start+" to "+run.end_exclusive);
 add(card,"p",run.buckets+" buckets · "+run.buckets*x.interval_minutes+" minutes (end exclusive)");
 add(card,"p",run.observed_failures+" of "+run.observed_requests+" requests failed");
 add(card,"p","Observed weighted burn: "+value(run.burn_ratio,"×"),"value");
 const jump=add(card,"button","Show start in timeline","secondary");
 jump.type="button";jump.setAttribute("aria-label","Show run starting "+run.start+" in the timeline");
 jump.addEventListener("click",()=>{
 const i=run.start_bucket_index;
 if(current!==x||!Number.isInteger(i)||i<0||i>=x.buckets.length||x.buckets[i].start!==run.start)return;
 page=Math.floor(i/pageSize);renderPage(i);
 });
 }
}
function render(){
 const x=current;$("metrics").replaceChildren();
 $("scope").textContent={
 complete_observed_window:"Full bucket coverage. SLI and budget describe requests in this supplied window, not actual uptime.",
 partial_observed_only:"Partial bucket coverage. SLI and budget describe observed requests only; the full-window SLI and error budget are unknown.",
 unknown_no_traffic:"No observed requests. The SLI, error budget and burn ratio are unknown."
 }[x.scope];
 const cards=[
 ["Coverage",value(x.coverage_percent,"%")],
 ["Buckets",x.observed_buckets+" observed · "+x.missing_buckets+" missing · "+x.zero_traffic_buckets+" zero traffic"],
 ["Observed requests",String(x.observed_requests)],["Observed failures",String(x.observed_failures)],
 ["Observed SLI",value(x.sli_percent,"%")],["Allowed failures",value(x.allowed_failures)],
 ["Remaining failures",value(x.remaining_failures)],["Remaining budget fraction",value(x.remaining_fraction)],
 ["Burn ratio",value(x.burn_ratio,"×")],["Budget status",budgetStatus(x.budget_status)]
 ];
 for(const [label,text] of cards){const card=add($("metrics"),"article","");add(card,"p",label,"muted");add(card,"p",text,"value")}
 renderScenarios(x);renderWindows(x);renderContributors(x);renderEpisodes(x);page=0;renderPage();$("results").hidden=false;
}
function renderPage(focusIndex=-1){
 if(!current)return;
 const all=current.buckets,begin=page*pageSize,end=Math.min(begin+pageSize,all.length);
 $("pageinfo").textContent=(begin+1)+"–"+end+" of "+all.length+" buckets";
 $("prev").disabled=page===0;$("next").disabled=end===all.length;
 $("rows").replaceChildren();
 for(const [offset,b] of all.slice(begin,end).entries()){
 const tr=add($("rows"),"tr","");
 add(tr,"td",b.start);add(tr,"td",{"observed":"Observed","missing":"Missing","zero_traffic":"Zero traffic"}[b.state]);
 add(tr,"td",b.requests===null?"—":String(b.requests));add(tr,"td",b.failures===null?"—":String(b.failures));
 const cell=add(tr,"td",value(b.failure_percent,"%"));
 if(b.failure_percent!==null){const m=add(cell,"meter","");m.max=100;m.value=Number(b.failure_percent.decimal);m.setAttribute("aria-label","Failure percentage")}
 if(begin+offset===focusIndex){tr.tabIndex=-1;tr.focus()}
 }
}
$("prev").addEventListener("click",()=>{if(page>0){page--;renderPage()}});
$("next").addEventListener("click",()=>{if(current&&(page+1)*pageSize<current.buckets.length){page++;renderPage()}});
$("analysis").addEventListener("submit",async e=>{
 e.preventDefault();
 if(reading){$("status").textContent="Wait for the CSV file.";return}
 if($("submit").disabled)return;
 clear();const version=revision;
 const input={start:$("start").value,end:$("end").value,interval_minutes:Number($("interval").value),target_percent:$("target").value,compare_target_percent:$("compare-target").value,csv:$("csv").value};
 if($("lookback").value!=="")input.lookback_minutes=Number($("lookback").value);
 const body=JSON.stringify(input);
 if(new TextEncoder().encode(body).length>512*1024||new TextEncoder().encode($("csv").value).length>384*1024){$("status").textContent="Input exceeds the request or CSV limit.";return}
 $("submit").disabled=true;$("status").textContent="Analyzing…";
 try{
 const res=await fetch("/api/analyze",{method:"POST",headers:{"Content-Type":"application/json"},body});
 const text=await res.text();if(version!==revision)return;
 const out=JSON.parse(text);
 if(!res.ok)throw Error(out.error||"Analysis failed");
 if(!Array.isArray(out.buckets)||out.buckets.length!==out.expected_buckets||out.buckets.length>2000)throw Error("Unexpected analysis result");
 current=out;rawReport=text;render();$("status").textContent="Analysis ready.";
 }catch(err){if(version===revision){current=undefined;rawReport=undefined;$("results").hidden=true;$("status").textContent=err.message||"Analysis failed"}}
 finally{$("submit").disabled=false}
});
$("download").addEventListener("click",()=>{
 if(!rawReport)return;
 const url=URL.createObjectURL(new Blob([rawReport],{type:"application/json"}));const a=document.createElement("a");a.href=url;a.download="budgetscope-report.json";a.click();setTimeout(()=>URL.revokeObjectURL(url),500);
});
$("sample").click();
