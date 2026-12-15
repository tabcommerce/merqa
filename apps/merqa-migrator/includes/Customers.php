<?php
namespace Merqa\Migrator;
defined('ABSPATH') || exit;

final class Customers
{
    const ADDRESS = ['first_name','last_name','company','address_1','address_2','city','state','postcode','country','phone'];

    public static function addresses(array $meta,string $prefix=''): array
    {
        $addresses=[];
        foreach (['billing','shipping'] as $type) {
            $address=[];
            foreach (self::ADDRESS as $field) $address[$field]=$meta[$prefix.$type.'_'.$field] ?? null;
            if ($type==='billing') $address['email']=$meta[$prefix.'billing_email'] ?? null;
            $addresses[$type]=$address;
        }
        return $addresses;
    }

    public static function addressKeys(string $prefix=''): array
    {
        $keys=[$prefix.'billing_email'];
        foreach (['billing','shipping'] as $type) {
            foreach (self::ADDRESS as $field) $keys[]=$prefix.$type.'_'.$field;
        }
        return $keys;
    }

    public static function rows(string $kind,int $cursor,int $size): array
    {
        global $wpdb;
        // The site's serialized capabilities map may include per-user grants. Match
        // the boolean role entry while keeping the map out of the selected fields.
        $rows=Export::rows("SELECT ID AS id,user_email AS email,display_name,user_registered AS registered_at
            FROM $wpdb->users u WHERE ID>%d AND EXISTS (SELECT 1 FROM $wpdb->usermeta m WHERE m.user_id=u.ID
            AND m.meta_key=%s AND m.meta_value LIKE %s) ORDER BY ID LIMIT %d",
            $cursor,$wpdb->prefix.'capabilities','%s:8:"customer";b:1;%',$size);
        foreach ($rows as &$row) {
            $meta=Export::meta($wpdb->usermeta,'user_id',(int)$row['id'],['first_name','last_name','accepts_marketing',...self::addressKeys()]);
            $row+=self::addresses($meta);
            foreach (['first_name','last_name'] as $field) $row[$field]=$meta[$field] ?? null;
            $row['accepts_marketing']=in_array($meta['accepts_marketing'] ?? null,['1','yes','true'],true);
        }
        return $rows;
    }
}
