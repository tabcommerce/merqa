<?php
namespace Merqa\Migrator;

defined('ABSPATH') || exit;

/** Source evidence only. Neither a WPML language nor a Woo term is a Merqa destination. */
final class WPML
{
    private const FIELDS = [
        'product'=>['title','description','short_description','slug','seo_title','seo_description'],
        'page'=>['title','content','slug'], 'post'=>['title','content','excerpt','slug'],
        'product_cat'=>['title','description','slug'], 'attribute_term'=>['title'],
        'product_variation'=>['variation'], 'product_tag'=>['tag'], 'unsupported'=>['object'],
    ];

    private static function rows(string $sql): array
    {
        global $wpdb;
        $rows=$wpdb->get_results($sql,ARRAY_A);
        if ($wpdb->last_error!=='' || !is_array($rows)) throw new \RuntimeException('unreadable_source');
        return $rows;
    }

    private static function table(string $suffix, array $indexColumns): ?string
    {
        global $wpdb;
        $name=$wpdb->prefix.$suffix;
        $found=$wpdb->get_var($wpdb->prepare('SHOW TABLES LIKE %s',$wpdb->esc_like($name)));
        if ($wpdb->last_error!=='') throw new \RuntimeException('source_unavailable');
        if ($found!==$name) return null;
        $starts=array_filter(self::rows("SHOW INDEX FROM `$name`"),static fn($r)=>(int)$r['Seq_in_index']===1);
        if (array_diff($indexColumns,array_column($starts,'Column_name'))) throw new \RuntimeException('unreadable_source');
        return $name;
    }

    // Signed native export. The preview page below continues to return only field digests.
    public static function rowsForImport(int $cursor,int $size): array
    {
        global $wpdb;
        $tr=self::table('icl_translations',['translation_id','trid']);
        if (!$tr) return [];
        $langs=self::table('icl_languages',['code']);
        [, $default]=self::settings();
        $rows=Export::rows("SELECT t.translation_id AS id,t.element_type,t.element_id,t.trid,t.language_code,t.source_language_code
            FROM `$tr` t WHERE t.translation_id>%d AND t.source_language_code IS NOT NULL
            AND (t.element_type IN ('post_product','tax_product_cat','post_page') OR SUBSTR(t.element_type,1,7)='tax_pa_')
            AND EXISTS (SELECT 1 FROM `$tr` o WHERE o.trid=t.trid AND o.element_type=t.element_type AND o.source_language_code IS NULL)
            ORDER BY t.translation_id LIMIT %d",$cursor,$size);
        $items=[];
        foreach ($rows as $r) {
            $kind=self::kind($r['element_type']);
            [$why,$facts,$copy]=self::group($tr,$langs,$default,$r,$kind);
            if ($why!=='') {
                $items[]=['id'=>(int)$r['id'],'skip'=>$why];
                continue;
            }
            [,,$translated,,$original, $language,$locale]=$facts;
            if ($kind==='attribute_term') {
                $original=$facts[3]; // Catalog receipts use term_taxonomy_id.
                $src=Export::rows("SELECT t.name AS title FROM $wpdb->terms t JOIN $wpdb->term_taxonomy tt
                    ON tt.term_id=t.term_id WHERE tt.term_taxonomy_id=%d",$original)[0]??null;
            } elseif ($kind==='product_cat') {
                $src=Export::rows("SELECT t.name AS title,t.slug,tt.description FROM $wpdb->terms t JOIN $wpdb->term_taxonomy tt
                    ON tt.term_id=t.term_id WHERE tt.taxonomy='product_cat' AND t.term_id=%d",$original)[0]??null;
            } else {
                $src=Export::rows("SELECT post_title AS title,post_content AS content,post_excerpt AS excerpt,post_name AS slug
                    FROM $wpdb->posts WHERE ID=%d AND post_status='publish' AND post_password=''",$original)[0]??null;
                if ($src && $kind==='product') {
                    $src['description']=$src['content'];
                    $src['short_description']=$src['excerpt'];
                }
            }
            if (!$src) throw new \RuntimeException('source_removed');
            $fields=[];
            foreach (self::FIELDS[$kind] as $name) {
                if (str_starts_with($name,'seo_')) {
                    [$why,$value]=self::seo($translated,$name);
                    if ($why!=='') continue;
                    [$why,$from]=self::seo($original,$name);
                    if ($why!=='' && $why!=='empty_field') continue;
                } else {
                    $from=$src[$name]??'';
                    $value=$copy[$name]??null;
                }
                if (is_string($value) && trim($value)!=='') $fields[]=['name'=>$name,'source'=>(string)$from,'value'=>$value];
            }
            $items[]=$fields ? ['id'=>(int)$r['id'],'kind'=>$kind==='product_cat'?'collection':$kind,'original'=>$original,
                'locale'=>str_replace('-','_',$locale?:$language),'fields'=>$fields] : ['id'=>(int)$r['id'],'skip'=>'empty_field'];
        }
        return $items;
    }

    // Never export arbitrary String Translation values. Bind a registration by taxonomy key.
    private static function labels(array &$rows): void
    {
        $taxonomies=array_filter(array_unique(array_column($rows,'taxonomy')),static fn($t)=>str_starts_with($t,'pa_'));
        if (!$taxonomies || !($strings=self::table('icl_strings',['id'])) ||
            !($translations=self::table('icl_string_translations',['string_id']))) return;
        $langs=self::table('icl_languages',['code']);
        $locale=$langs?'COALESCE(l.default_locale,t.language)':'t.language';
        $join=$langs?"LEFT JOIN `$langs` l ON l.code=t.language":'';
        foreach ($taxonomies as $tax) {
            $slug=substr($tax,3);
            $matches=Export::rows("SELECT id FROM `$strings` WHERE context IN ('woocommerce','WooCommerce','woocommerce-multilingual')
                AND name IN (%s,%s,%s,%s) LIMIT 2",$tax,"attribute_$slug","attribute_label_$slug","Attribute $slug");
            if (count($matches)!==1) continue;
            $labels=Export::rows("SELECT $locale AS locale,t.value FROM `$translations` t $join
                WHERE t.string_id=%d AND t.status=10 AND OCTET_LENGTH(t.value) BETWEEN 1 AND 1024",$matches[0]['id']);
            foreach ($rows as &$row) {
                if ($row['taxonomy']!==$tax) continue;
                foreach ($labels as $label) {
                    if (self::language($label['locale'])) $row['taxonomy_labels'][]=$label;
                }
            }
            unset($row);
        }
    }

    // Only the original becomes a native object. IDs in WPML's taxonomy rows are term taxonomy IDs.
    public static function markTranslated(string $kind,array &$rows): void
    {
        $tr=self::table('icl_translations',['translation_id','trid']);
        if (!$tr) return;
        if ($kind==='terms') self::labels($rows);
        $ids=array_map('intval',array_column($rows,'id'));
        $slots=implode(',',array_fill(0,count($ids),'%d'));
        $matches=Export::rows("SELECT element_id,element_type FROM `$tr` WHERE source_language_code IS NOT NULL
            AND element_id IN ($slots) AND (element_type IN ('post_product','post_page','tax_product_cat') OR SUBSTR(element_type,1,7)='tax_pa_')",...$ids);
        $translated=[];
        foreach ($matches as $r) $translated[$r['element_type']][(int)$r['element_id']]=true;
        foreach ($rows as &$r) {
            $type=match($kind){'products'=>'post_product','terms'=>'tax_'.$r['taxonomy'],default=>'post_'.$r['type']};
            if (isset($translated[$type][(int)$r['id']])) $r['translated']=true;
        }
    }

    private static function settings(): array
    {
        global $wpdb;
        $slots=[]; $default='';
        $rows=self::rows("SELECT option_name,CASE WHEN OCTET_LENGTH(option_value)<=262144 THEN option_value END AS raw_value
            FROM $wpdb->options WHERE option_name IN ('icl_sitepress_settings','_wcml_settings')");
        foreach ($rows as $r) {
            $s=@unserialize((string)$r['raw_value'],['allowed_classes'=>false,'max_depth'=>16]);
            if (!is_array($s)) throw new \RuntimeException('unreadable_source');
            if ($r['option_name']==='icl_sitepress_settings') {
                $default=$s['default_language']??'';
                if (!is_string($default)) throw new \RuntimeException('unreadable_source');
                $slots[1]=match ($s['language_negotiation_type']??null) {1,'1'=>'directory',2,'2'=>'domain',3,'3'=>'parameter',default=>'unknown'};
            } else {
                $flag=$s['enable_multi_currency']??0;
                $slots[2]=match ($flag) {1,'1',true=>'multicurrency_on',0,'0','',false=>'multicurrency_off',default=>throw new \RuntimeException('unreadable_source')};
                $currencies=$s['currency_options']??[];
                if (!is_array($currencies)) throw new \RuntimeException('unreadable_source');
                foreach (array_keys($currencies) as $c) {
                    if (!is_string($c) || !preg_match('/^[A-Z]{3}$/D',$c)) continue;
                    $slots[3+(ord($c[0])-65)*676+(ord($c[1])-65)*26+ord($c[2])-65]=$c;
                }
            }
        }
        ksort($slots,SORT_NUMERIC);
        return [$slots,$default];
    }

    private static function kind(string $type): string
    {
        return match ($type) {
            'post_product'=>'product','post_page'=>'page','post_post'=>'post','post_product_variation'=>'product_variation',
            'tax_product_cat'=>'product_cat','tax_product_tag'=>'product_tag',default=>preg_match('/^tax_pa_[a-z0-9_-]+$/D',$type)?'attribute_term':'unsupported',
        };
    }

    public static function page(int $after, int $position, ?int $upper, ?array $bounds, int $first): array
    {
        global $wpdb;
        $tr=self::table('icl_translations',['translation_id','trid']);
        $str=self::table('icl_strings',['id']);
        $langs=self::table('icl_languages',['code']);
        [$settings,$default]=self::settings();
        if (!$tr && ($upper!==null && $upper>0 || $str || $langs || isset($settings[1]))) throw new \RuntimeException('source_missing');
        if (!$str && ($bounds['strings']??0)>0) throw new \RuntimeException('source_missing');
        $reason='';
        if (!$tr && !$settings) {
            if ($upper!==null) throw new \RuntimeException('source_missing');
            $reason='source_missing';
        }
        // Match the exact ASCII keys even on case-insensitive WordPress collations. Never select meta_value.
        $prefixes=['_regular_price_','_sale_price_','_price_'];
        $like=implode(' OR ',array_map(static fn($k)=>$wpdb->prepare('m.meta_key LIKE %s',$wpdb->esc_like($k).'___'),$prefixes));
        $hex=implode('|',array_map(static fn($k)=>strtoupper(bin2hex($k)),$prefixes));
        $prices="FROM $wpdb->postmeta m JOIN $wpdb->posts p ON p.ID=m.post_id WHERE p.post_type IN ('product','product_variation') AND ($like) AND HEX(m.meta_key) REGEXP '^($hex)(4[1-9A-F]|5[0-9A]){3}$'";
        $translations="FROM `$tr` WHERE source_language_code IS NOT NULL";
        $upper??=$tr?(int)self::rows("SELECT MAX(translation_id) hi $translations")[0]['hi']:0;
        $bounds??=['strings'=>$str?(int)self::rows("SELECT MAX(id) hi FROM `$str`")[0]['hi']:0,
            'prices'=>$reason===''?(int)self::rows("SELECT MAX(m.meta_id) hi $prices")[0]['hi']:0,'settings'=>array_key_last($settings)??0];
        $slots=[]; $groups=[];
        $add=static function (int $id,int $slot,string $kind,string $field,string $reason) use (&$slots,$after,$position) {
            if ($id>$after || ($id===$after && $position && $slot>$position)) $slots[]=[$id,$slot,$kind,$field,$reason];
        };
        // One extra identity covers a partially consumed row; another detects a split at the end.
        $limit=$first+2;
        if ($tr && $upper>0 && $after<=$upper) {
            $rows=self::rows($wpdb->prepare("SELECT translation_id,element_type,element_id,trid,language_code,source_language_code $translations
                AND translation_id BETWEEN %d AND %d ORDER BY translation_id LIMIT %d",$after,$upper,$limit));
            foreach ($rows as $r) {
                $id=(int)$r['translation_id']; $kind=self::kind((string)$r['element_type']); $groups[$id]=$r;
                foreach (self::FIELDS[$kind] as $i=>$f) $add($id,$i+1,$kind,$f,'');
            }
        }
        if ($str && $bounds['strings']>0 && $after<=$bounds['strings']) {
            foreach (self::rows($wpdb->prepare("SELECT id FROM `$str` WHERE id BETWEEN %d AND %d ORDER BY id LIMIT %d",$after,$bounds['strings'],$limit)) as $r) {
                $add((int)$r['id'],7,'wpml_string','string','string_unmapped');
            }
        }
        if ($bounds['prices']>0 && $after<=$bounds['prices']) {
            foreach (self::rows($wpdb->prepare("SELECT m.meta_id,m.meta_key $prices AND m.meta_id BETWEEN %d AND %d ORDER BY m.meta_id LIMIT %d",$after,$bounds['prices'],$limit)) as $r) {
                $add((int)$r['meta_id'],8,'wcml_price',substr($r['meta_key'],-3),'inventory_only');
            }
        }
        $n=0;
        foreach ($settings as $id=>$field) {
            if ($id<$after) continue;
            if ($id>$bounds['settings'] || ++$n>$limit) break;
            $add($id,9,'wpml_setting',$field,'inventory_only');
        }
        usort($slots,static fn($a,$b)=>($a[0]<=>$b[0]) ?: ($a[1]<=>$b[1]));
        $items=[]; $last=0; $resolvedID=0;
        foreach (array_slice($slots,0,$first) as [$id,$last,$kind,$field,$why]) {
            $facts=[]; $digest='';
            if ($why==='') {
                if ($resolvedID!==$id) {
                    [$failure,$factsForGroup,$copy]=self::group($tr,$langs,$default,$groups[$id],$kind);
                    $resolvedID=$id;
                }
                $facts=$factsForGroup; $why=$failure;
                if ($why==='') {
                    $value=$copy[$field]??null;
                    if (str_starts_with($field,'seo_')) [$why,$value]=self::seo((int)$groups[$id]['element_id'],$field);
                    if ($why==='') {
                        if (!is_string($value) || preg_match('//u',$value)!==1) $why='unreadable_source';
                        elseif (!preg_match('/\S/u',$value)) $why='empty_field';
                        else { $why='target_unverified'; $digest=hash('sha256',$value); }
                    }
                }
            }
            $item=['key'=>$kind.':'.$id,'field'=>$field,'reason'=>$why];
            $item['version']=hash('sha256',json_encode([$item,$facts,$digest],JSON_THROW_ON_ERROR));
            $items[]=$item; $after=$id;
        }
        $position=($slots[$first][0]??null)===$after?$last:0;
        $done=count($items)<$first || ($after===max($upper,max($bounds)) && !$position);
        return ['upper'=>$upper,'wpml_bounds'=>$bounds,'after'=>$after,'position'=>$position,'done'=>$done,'reason'=>$reason,'items'=>$items];
    }

    private static function group(string $tr, ?string $langs,string $default,array $r,string $kind): array
    {
        global $wpdb;
        $id=(int)$r['element_id']; $group=(int)$r['trid']; $type=$r['element_type']; $language=$r['language_code'];
        if (in_array($kind,['product_tag','product_variation','unsupported'],true)) return ['unsupported',[],[]];
        if ($id<=0 || $group<=0 || !self::language($language) || !self::language($r['source_language_code'])) return ['unreadable_source',[],[]];
        $original=self::rows($wpdb->prepare("SELECT element_id,language_code FROM `$tr` WHERE trid=%d AND element_type=%s AND source_language_code IS NULL LIMIT 2",$group,$type));
        if (!$original) return ['source_removed',[],[]];
        $oid=(int)$original[0]['element_id']; $ol=$original[0]['language_code'];
        if (count($original)!==1 || $oid<1 || $oid===$id || !self::language($ol)) return ['unreadable_source',[],[]];
        if ($language===$ol || ($default!=='' && $ol!==$default)) return ['source_language',[],[]];
        $locale=$langs?(self::rows($wpdb->prepare("SELECT default_locale FROM `$langs` WHERE code=%s LIMIT 1",$language))[0]['default_locale']??''):'';
        if ($locale!=='' && !self::language($locale)) return ['unreadable_source',[],[]];
        $tax=str_starts_with($type,'tax_');
        $native=substr($type,$tax?4:5);
        $from=$tax?"FROM $wpdb->term_taxonomy tt JOIN $wpdb->terms t ON t.term_id=tt.term_id WHERE tt.taxonomy=%s AND tt.term_taxonomy_id=%d":
            "FROM $wpdb->posts WHERE post_type=%s AND ID=%d";
        $identity=$tax?'t.term_id AS id,1 AS visible':"ID AS id,(post_status='publish' AND post_password='') AS visible";
        $orig=self::rows($wpdb->prepare("SELECT $identity $from",$native,$oid))[0]??null;
        if (!$orig) return ['source_removed',[],[]];
        $fields=$tax?['title'=>'t.name','description'=>'tt.description','slug'=>'t.slug']:
            ['title'=>'post_title','content'=>'post_content','excerpt'=>'post_excerpt','slug'=>'post_name'];
        $select=$identity;
        foreach ($fields as $f=>$col) $select.=",CASE WHEN OCTET_LENGTH($col)<=65536 THEN $col END AS $f";
        $copy=self::rows($wpdb->prepare("SELECT $select $from",$native,$id))[0]??null;
        if (!$copy) return ['source_removed',[],[]];
        if (!$copy['visible'] || !$orig['visible']) return ['unpublished',[],[]];
        if ($kind==='product') { $copy['description']=$copy['content']; $copy['short_description']=$copy['excerpt']; }
        return ['',[$group,$id,(int)$copy['id'],$oid,(int)$orig['id'],$language,$locale,$ol,$r['source_language_code']],$copy];
    }

    private static function language($code): bool
    {
        return is_string($code) && strlen($code)<=35 && preg_match('/^[A-Za-z][A-Za-z0-9]*(?:[-_][A-Za-z0-9]+)*$/D',$code)===1;
    }

    private static function seo(int $post,string $field): array
    {
        global $wpdb;
        $keys=$field==='seo_title'?['_yoast_wpseo_title','rank_math_title']:['_yoast_wpseo_metadesc','rank_math_description'];
        $rows=self::rows($wpdb->prepare("SELECT meta_key,CASE WHEN OCTET_LENGTH(meta_value)<=65536 THEN meta_value END AS v FROM $wpdb->postmeta
            WHERE post_id=%d AND meta_key IN (%s,%s) AND meta_value<>'' ORDER BY meta_id LIMIT 3",$post,...$keys));
        if (count(array_unique(array_column($rows,'meta_key')))!==count($rows)) return ['unreadable_source',null];
        $values=array_column($rows,'v');
        foreach ($values as $v) if (!is_string($v) || preg_match('//u',$v)!==1 || is_serialized($v)) return ['unreadable_source',null];
        if (count(array_unique($values))>1) return ['seo_conflict',null];
        $value=$values[0]??'';
        return [preg_match('/%[a-z_][^%\s]*%/i',$value)?'template':'',$value];
    }
}
