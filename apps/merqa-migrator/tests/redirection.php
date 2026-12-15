<?php
// CLI-only source fixture. Execute the actual adapter's SQL against a non-default
// prefix in SQLite (Python stdlib); the Runner suite separately owns WP/MySQL.
if (PHP_SAPI !== 'cli') exit;
define('ABSPATH', __DIR__);
define('ARRAY_A', 'ARRAY_A');
require dirname(__DIR__).'/includes/Redirection.php';

require __DIR__.'/SourceFixture.php';
$db=tempnam(sys_get_temp_dir(),'merqa-src');
try {
    $wpdb=new SourceFixture($db);
    $page=static fn($after,$upper,$first)=>\Merqa\Migrator\Redirection::page($after,$upper,$first);
    check($page(0,null,2)['reason']==='source_missing','missing source');
    $sql=static fn($q)=>$wpdb->get_results($q,ARRAY_A);
    $sql('CREATE TABLE shop_x_options(option_name text PRIMARY KEY,option_value text)');
    $sql("INSERT INTO shop_x_options VALUES ('redirection_options','".serialize(['flag_case'=>false])."')");
    $sql('CREATE TABLE shop_x_redirection_items(id INTEGER PRIMARY KEY, group_id int, status text, regex int, match_type text, match_data text, action_type text, action_code int, url text, action_data text)');
    $sql('CREATE TABLE shop_x_redirection_groups(id INTEGER PRIMARY KEY,status text)');
    $sql("INSERT INTO shop_x_redirection_groups VALUES (1,'enabled'),(2,'disabled')");
    $add=static fn($id,$group,$match)=>$sql("INSERT INTO shop_x_redirection_items VALUES ($id,$group,'enabled',0,'url','$match','url',302,'/old-$id','/new')");
    $add(5,1,''); $add(9,2,''); $add(12,1,'oops');
    $first=$page(0,null,2);
    check(!$first['done'] && $first['upper']===12 && $first['after']===9,'bounded first page');
    check($first['items'][0]['key']==='5' && $first['items'][0]['value']===['from'=>'/old-5','to'=>'/new','code'=>302], 'candidate');
    check($first['items'][1]['reason']==='disabled' && !isset($first['items'][1]['value']), 'disabled group');
    $add(24,1,'');
    $last=$page(9,12,2);
    check($last['done'] && count($last['items'])===1 && $last['items'][0]['reason']==='unreadable_source', 'damaged cell and frozen bound');
    check($first['items']===$page(0,12,2)['items'], 'retry stable versions');
    $sql('DROP TABLE shop_x_redirection_items');
    try { $page(9,12,2); throw new LogicException('source loss accepted'); } catch (RuntimeException $e) { check($e->getMessage()==='source_missing','named loss'); }
    echo "PASS redirection source pages\n";
    require dirname(__DIR__).'/includes/RankMathRedirects.php';
    $rank=static fn($after,$pos,$upper,$first)=>\Merqa\Migrator\RankMathRedirects::page($after,$pos,$upper,$first);
    check($rank(0,0,null,2)['reason']==='source_missing','missing Rank Math');
    $sql('CREATE TABLE shop_x_rank_math_redirections(id INTEGER PRIMARY KEY,sources text,status text,url_to text,header_code int)');
    $patterns=serialize([['pattern'=>'a','comparison'=>'exact'],['pattern'=>'b.*','comparison'=>'regex'],['pattern'=>'/c','comparison'=>'exact']]);
    $sql("INSERT INTO shop_x_rank_math_redirections VALUES(27,'$patterns','active','/new',302),(32,'broken','active','/new',301)");
    $p=$rank(0,0,null,2);
    check($p['upper']===32 && $p['after']===27 && $p['position']===2 && !$p['done'],'Rank Math inner cursor');
    check($p['items'][0]['value']===['from'=>'/a','to'=>'/new','code'=>302] && $p['items'][1]['reason']==='regex','Rank Math patterns');
    $sql("INSERT INTO shop_x_rank_math_redirections VALUES(36,'$patterns','active','/other',301)");
    $q=$rank(27,2,32,2);
    check($q['done'] && array_column($q['items'],'key')===['27:3','32:1'] && $q['items'][1]['reason']==='unreadable_source','resume inner row and exclude new rows');
    check($q===$rank(27,2,32,2),'stable pattern replay');
    echo "PASS Rank Math multi-pattern pages\n";
} finally { unlink($db); }
