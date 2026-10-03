"""Integer allocation across committed AutoDJ refills; independent of batch size."""


def counts_from(config, size):
    balance = config.get('distribution')
    if balance is None:
        # Legacy sessions start accounting at their first successful new refill.
        return [0] * size
    counts = balance.get('counts')
    if balance.get('version') != 1 or not isinstance(counts, list) or len(counts) != size or any(type(n) is not int or n < 0 for n in counts):
        raise ValueError('AutoDJ 소스별 추가 기록을 확인하세요.')
    return list(counts)


def continuing_targets(weights, count, selected):
    """Carry each source's proportional deficit instead of rounding each batch anew.

    Only actual committed selections enter `selected`. Failed provider requests or
    discarded queue edits must never consume allocations. No floats or random odds.
    """
    if not weights or len(weights) != len(selected) or any(type(w) is not int or w <= 0 for w in weights) or any(type(n) is not int or n < 0 for n in selected):
        raise ValueError('Invalid source allocation')
    total = sum(weights); completed = sum(selected)
    credit = [completed * weight - n * total for weight, n in zip(weights, selected)]
    targets = [0] * len(weights)
    for _ in range(count):
        credit = [value + weight for value, weight in zip(credit, weights)]
        index = max(range(len(weights)), key=lambda i: credit[i])
        targets[index] += 1
        credit[index] -= total
    return targets
