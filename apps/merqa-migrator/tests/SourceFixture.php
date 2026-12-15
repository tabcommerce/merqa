<?php
if (PHP_SAPI !== 'cli') exit;
final class SourceFixture {
    public string $prefix = 'shop_x_';
    public string $users = 'shop_x_users';
    public string $usermeta = 'shop_x_usermeta';
    public string $options = 'shop_x_options';
    public string $posts = 'shop_x_posts';
    public string $postmeta = 'shop_x_postmeta';
    public string $termmeta = 'shop_x_termmeta';
    public string $terms = 'shop_x_terms';
    public string $term_taxonomy = 'shop_x_term_taxonomy';
    public string $comments = 'shop_x_comments';
    public string $commentmeta = 'shop_x_commentmeta';
    public bool $readOnly = false;
    public string $last_error = '';
    public function __construct(private string $db) {}
    public function esc_like($v) { return addcslashes($v, '_%\\'); }
    public function prepare($sql,...$args) {
        return preg_replace_callback('/%[ds]/', static function ($m) use (&$args) {
            $v = array_shift($args);
            return $m[0] === '%d' ? (string)(int)$v : "'".str_replace("'","''",$v)."'";
        },$sql);
    }
    public function get_results($sql,$mode) {
        $py = <<<'PY'
import sqlite3,json,sys,re
c=sqlite3.connect(sys.argv[1]); c.row_factory=sqlite3.Row
if sys.argv[3]=="1": c.execute("PRAGMA query_only=ON")
sql=sys.argv[2]
if sql.startswith('SHOW TABLES LIKE '): sql="SELECT name FROM sqlite_master WHERE type='table' AND name LIKE "+sql[17:]+" ESCAPE '\\'"
elif sql.startswith('SHOW INDEX FROM '):
    table=sql[16:].strip('`')
    sql=f"SELECT pk Seq_in_index,name Column_name FROM pragma_table_info('{table}') WHERE pk>0 UNION ALL SELECT i.seqno+1,i.name FROM pragma_index_list('{table}') l,pragma_index_info(l.name) i"
else: sql=re.sub(r"((?:meta_key|option_name) LIKE '[^']*')",lambda m:m[0]+" ESCAPE '\\'",sql)
c.create_function('CONCAT',-1,lambda *args: ''.join(map(str,args)))
c.create_function('FIND_IN_SET',2,lambda i,csv: str(i) in csv.split(','))
c.create_function('REGEXP',2,lambda pattern,value: bool(re.search(pattern,value)))
c.create_function('OCTET_LENGTH',1,lambda s:len(s.encode()) if s is not None else None)
print(json.dumps([dict(r) for r in c.execute(sql)])); c.commit()
PY;
        exec('python3 -c '.escapeshellarg($py).' '.escapeshellarg($this->db).' '.escapeshellarg($sql).' '.($this->readOnly ? '1' : '0'),$lines,$rc);
        if ($rc !== 0) throw new RuntimeException('Unexpected fixture SQL');
        return json_decode(implode($lines),true,32,JSON_THROW_ON_ERROR);
    }
    public function get_var($sql) { $rows=$this->get_results($sql, ARRAY_A); return $rows ? array_values($rows[0])[0] : null; }
}
function check($ok,$why) { if (!$ok) throw new RuntimeException($why); }
